package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/journal/commitlog"
	"github.com/osmiadb/osmia/internal/node"
)

// A run on a server runs the load of batches and queries of a seed through
// the public entries of a server that keeps its data in a data directory.
// The server runs in child processes of the test binary, one life after the
// other, on one data directory:
//
//   - Life 0 runs the setup batch, which creates the tables, and then the
//     workers of the load. Then SIGTERM stops the server.
//   - Life 1 starts the server again on the data directory, and reads every
//     table of the load with a Query. Then SIGTERM stops the server.
//
// The WAL of the server removes the segments whose entries are all in a
// checkpoint, which the server makes after a set amount of entries and at
// its stop. The disk of the server process keeps each removed segment in the
// directory removed-wal of the run. With the small thresholds of the
// test-only build, which the server process turns on, the server makes
// checkpoints while the load runs.
//
// The harness then reads the committed entries from the WAL of the data
// directory and from the removed segments, and checks the history against
// them with CheckTransactions. It also checks each stop with CheckStop, the
// replay of the committed entries from the empty state against the
// checkpoint that the server made at its last stop, with the committed
// entries after it, with CheckReplay, that state with CheckState and
// CheckRemovedKeys, and the leader times of the entries with
// CheckLeaderTime. Then a serial run sends
// the batches again, one at a time, to a new server, and CheckSerial and
// CheckSerialState check it.

// ServerLogLayer is the name of the Journal of a run on a server: the WAL
// in the data directory of the server.
const ServerLogLayer = "server"

// ServerConfig is the configuration of a run on a server.
type ServerConfig struct {
	Seed Seed
	// Root is the directory that holds the directories of the runs, on the
	// disk of the operating system.
	Root string
}

// The directories of the data directory of a server.
const (
	serverWALDir   = "wal"
	serverStateDir = "state"
)

// removedWALDir is the directory of a run that keeps the segments that the
// WAL of the server removed.
const removedWALDir = "removed-wal"

// RunServer runs the load of cfg.Seed on a server, checks the record of the
// run, and returns it. A run that finds a violation keeps its record, the
// data directory of the server, and the output of each life in its directory
// under cfg.Root. Result.Kept names that directory.
//
// RunServer returns an error when it cannot run the load or check it, which
// is a defect in the harness or in its environment. Then it also keeps the
// directory of the run, and the error names it.
func RunServer(ctx context.Context, cfg ServerConfig) (*Result, error) {
	if err := os.MkdirAll(cfg.Root, 0o755); err != nil {
		return nil, fmt.Errorf("make the directory of the runs: %w", err)
	}
	dir, err := os.MkdirTemp(cfg.Root, fmt.Sprintf("%s-seed-%s-", ServerLogLayer, cfg.Seed))
	if err != nil {
		return nil, fmt.Errorf("make the directory of the run: %w", err)
	}
	res := &Result{Seed: cfg.Seed, LogLayer: ServerLogLayer}
	if err := runServerLives(ctx, cfg.Seed, dir, res); err != nil {
		res.Kept = dir
		if kerr := res.Keep(dir); kerr != nil {
			err = errors.Join(err, kerr)
		}
		return nil, fmt.Errorf("run the seed %s on a server, kept in %s: %w", cfg.Seed, dir, err)
	}
	if len(res.Violations) == 0 {
		if err := os.RemoveAll(dir); err != nil {
			return nil, fmt.Errorf("remove the directory of the run: %w", err)
		}
		return res, nil
	}
	res.Kept = dir
	if err := res.Keep(dir); err != nil {
		return nil, fmt.Errorf("keep the run of the seed %s in %s: %w", cfg.Seed, dir, err)
	}
	return res, nil
}

// runServerLives runs the lives of a run on a server in the directory dir,
// and checks the record.
func runServerLives(ctx context.Context, seed Seed, dir string, res *Result) error {
	lives := []serverLife{{load: true, small: true}, {small: true}}
	_, err := runServerRun(ctx, serverRun{seed: seed, lives: lives, serial: true}, dir, res)
	return err
}

// checkServerRun reads the committed entries of the run in the directory
// dir, whose data directory is dataDir, and checks the record of the run in
// res. clean says that the last life of the run ended with the stop that
// SIGTERM asks for, so that the checkpoint of that stop holds every
// committed entry. Then checkServerRun also checks the state of that
// checkpoint, and with serial, it runs the serial run. killed are the lives
// that a kill ended.
func checkServerRun(ctx context.Context, dir, dataDir string, res *Result, clean, serial bool, killed []int) error {
	commits, err := readCommits(ctx, filepath.Join(dataDir, serverWALDir), filepath.Join(dir, removedWALDir), filepath.Join(dir, "readback"))
	if v, ok := engineFailure(err); ok {
		res.Violations = append(res.Violations, v)
		return nil
	}
	if err != nil {
		return err
	}
	res.Commits = commits.commits
	ops, err := Ops(res.History)
	if err != nil {
		return fmt.Errorf("read the history: %w", err)
	}
	tc, err := checkTransactions(ops, res.Commits)
	if err != nil {
		return fmt.Errorf("check the history: %w", err)
	}
	res.Violations = append(res.Violations, tc.violations...)
	replay := Replay{Path: PathEmpty, State: commits.state}
	if commits.refused != nil {
		replay.Error = commits.refused.Error()
	}
	res.Replays = []Replay{replay}
	if clean {
		// The state of the run is the state that the server kept in its
		// checkpoint at its last stop, which SIGTERM began, with the
		// committed entries after the checkpoint, as the next start applies
		// them. The checkpoint has every committed entry of the requests,
		// which the stop waits for. An entry that the leader committed by
		// itself while it stopped, as a removal of the expired records of the
		// idempotency keys, can stay in the WAL after the checkpoint.
		m, err := openStop(dataDir, res.Commits)
		if err != nil {
			res.Violations = append(res.Violations, Violation{Check: CheckNameReplay, Invariant: "TX-1", Message: fmt.Sprintf("the state that the server kept at its stop does not open, or does not apply the committed entries after it: %v", err)})
		} else {
			state, err := stateOf(m.Machine)
			if err == nil {
				res.Layers, err = m.layers()
			}
			if cerr := m.Close(); cerr != nil {
				err = errors.Join(err, cerr)
			}
			if v, ok := engineFailure(err); ok {
				res.Violations = append(res.Violations, v)
				return nil
			}
			if err != nil {
				return fmt.Errorf("read the state that the server kept at its stop: %w", err)
			}
			res.Live = state
			res.Violations = append(res.Violations, CheckReplay(res.Live, res.Replays)...)
			res.Violations = append(res.Violations, CheckState(res.Layers)...)
			res.Violations = append(res.Violations, CheckRemovedKeys(res.Commits, res.Live, res.Layers)...)
			if serial {
				sv, err := checkSerial(ctx, filepath.Join(dir, "serial"), tc, res.Layers)
				if err != nil {
					return err
				}
				res.Violations = append(res.Violations, sv...)
			}
		}
	}
	res.Violations = append(res.Violations, CheckLeaderTime(res.Commits)...)
	res.Scenes.Add(CountScenes(res.History, res.Commits))
	res.Scenes.Add(countTxScenes(ops, len(res.History)))
	res.Scenes.Add(countRuleScenes(ops, len(res.History)))
	res.Scenes.Add(tc.scenes)
	res.Scenes[SceneKillAfterPurge] += countKillsAfterPurge(tc, killed)
	return nil
}

// openStop opens the state that a server kept in the data directory dataDir
// at its stop, and applies to it the commits after its last entry, in
// order, as the next start of the server does.
func openStop(dataDir string, commits []Commit) (*machine, error) {
	m, err := openMachine(vfs.OS{}, filepath.Join(dataDir, serverStateDir), nil)
	if err != nil {
		return nil, err
	}
	for _, c := range commits {
		if c.LSN <= m.AppliedLSN() {
			continue
		}
		if err := m.Apply(c.LSN, c.Data); err != nil {
			return nil, errors.Join(fmt.Errorf("apply the committed entry at LSN %d: %w", c.LSN, err), m.Close())
		}
	}
	return m, nil
}

// serverArgs returns the settings of a server on the data directory dataDir,
// on the address of serverHost, and on a port that the operating system
// chooses.
func serverArgs(dataDir string) []string {
	return []string{"--data-dir", dataDir, "--listen", serverHost() + ":0"}
}

// runServerLife runs life i of a run in the directory dir: it starts a
// server on the data directory dataDir, runs load against its address, and
// stops the server with SIGTERM. It returns how the server ended, and keeps
// the output of the server in dir. The server has the small thresholds of
// the test-only build, and keeps the segments that its WAL removes in the
// directory removedWALDir of dir.
func runServerLife(ctx context.Context, dir string, i int, dataDir string, load func(addr string) error) (Stop, error) {
	keep := filepath.Join(dir, removedWALDir)
	if err := os.MkdirAll(keep, 0o755); err != nil {
		return Stop{}, fmt.Errorf("life %d: make the directory of the removed WAL segments: %w", i, err)
	}
	spec := serverSpec{Args: serverArgs(dataDir), KeepWAL: keep, SmallThresholds: true}
	p, err := startServer(ctx, dir, fmt.Sprintf("life-%d.spec.json", i), spec, nil)
	if err != nil {
		return Stop{}, fmt.Errorf("life %d: %w", i, err)
	}
	// A server that stopped before it served has no address, and the stop
	// check reports it.
	var loadErr error
	if p.addr != "" {
		loadErr = load(p.addr)
	}
	stop, err := endServer(p, dir, i, syscall.SIGTERM)
	if err = errors.Join(loadErr, err); err != nil {
		return Stop{}, fmt.Errorf("life %d: %w", i, err)
	}
	return stop, nil
}

// endServer sends sig to the server process p of life i, waits for its
// exit, keeps its output in dir, and returns how it ended.
func endServer(p *serverProcess, dir string, i int, sig syscall.Signal) (Stop, error) {
	signalErr := p.signal(sig)
	code, killed, err := p.wait()
	if err = errors.Join(signalErr, err); err != nil {
		return Stop{}, err
	}
	stdout := p.out.text()
	for name, out := range map[string]string{"stdout": stdout, "stderr": p.stderr.String()} {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("life-%d.%s", i, name)), []byte(out), 0o644); err != nil {
			return Stop{}, fmt.Errorf("keep the %s of the server process: %w", name, err)
		}
	}
	if code == childFailed {
		return Stop{}, fmt.Errorf("the server process could not run the server: %s", strings.TrimSpace(p.stderr.String()))
	}
	lines, err := ParseLogLines([]byte(stdout))
	if err != nil {
		return Stop{}, fmt.Errorf("the stdout of the server process is not log lines: %w", err)
	}
	if killed {
		return Stop{Killed: true, Lines: lines}, nil
	}
	stop := Stop{Stopped: code != 0, ExitCode: code, Lines: lines}
	if code != 0 {
		stop.Cause = fmt.Sprintf("the server process of life %d exited with the code %d after %v; its stderr: %s", i, code, sig, strings.TrimSpace(p.stderr.String()))
	}
	return stop, nil
}

// copySegments copies the WAL segments, the files *.wal, in the directory
// from to the directory into. A directory from that does not exist has no
// segment.
func copySegments(from, into string) error {
	entries, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list the WAL segments in %s: %w", from, err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), walSuffix) || !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(from, e.Name()))
		if err != nil {
			return fmt.Errorf("read the WAL segment %s: %w", e.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(into, e.Name()), data, 0o644); err != nil {
			return fmt.Errorf("copy the WAL segment %s: %w", e.Name(), err)
		}
	}
	return nil
}

// readBackRecord is what readCommits read from a WAL.
type readBackRecord struct {
	commits []Commit
	// state is the state of the replay of the commits from the empty state,
	// and refused says why the State Machine refused an entry, or is nil.
	state   State
	refused error
}

// readCommits reads every committed entry of the WAL in the directory
// walDir, from the first entry, and replays the entries into a new State
// Machine. It copies the segments that the WAL removed, the files *.wal in
// the directory removed, and then the segments of the WAL, into the new
// directory into, and reads the copy. So
// the replay starts at the first entry, and the data directory does not
// change.
func readCommits(ctx context.Context, walDir, removed, into string) (_ *readBackRecord, err error) {
	if err := os.Mkdir(into, 0o755); err != nil {
		return nil, fmt.Errorf("make the directory of the copy of the WAL: %w", err)
	}
	for _, from := range []string{removed, walDir} {
		if err := copySegments(from, into); err != nil {
			return nil, err
		}
	}
	cl, err := commitlog.Open(vfs.OS{}, into, commitlog.Options{})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("open the copy of the CommitLog: %w", err)
		}
		return nil, fmt.Errorf("open the copy of the CommitLog, which starts at the first entry of the WAL: the WAL dropped segments that the commit order needs, or it is broken: %w", err)
	}
	defer func() {
		if cerr := cl.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the copy of the CommitLog: %w", cerr))
		}
	}()
	m, err := newMachine()
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := m.Close(); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}()
	t := &tap{m: m.Machine, applied: m.AppliedLSN()}
	if err := cl.ScanShard(ctx, node.DefaultShardID, t.Apply); err != nil {
		return nil, fmt.Errorf("read the committed entries of the copy of the CommitLog: %w", err)
	}
	state, err := stateOf(m.Machine)
	if err != nil {
		return nil, err
	}
	return &readBackRecord{commits: t.commits, state: state, refused: t.refused}, nil
}
