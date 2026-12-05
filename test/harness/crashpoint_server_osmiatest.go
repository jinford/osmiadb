//go:build osmiatest

package harness

import (
	"context"
	binenc "encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/format/shardmap"
	"github.com/osmiadb/osmia/internal/journal"
	"github.com/osmiadb/osmia/internal/journal/commitlog"
	"github.com/osmiadb/osmia/internal/node"
	"github.com/osmiadb/osmia/internal/storage/statemachine"
	"github.com/osmiadb/osmia/internal/testkit/testworkers"
)

// A crash point run on a server records a fixed scenario of batches on a
// server process whose data directory is on a disk in memory that records
// each write and each sync (vfs.Recording): the setup and the first batches
// of the first workers of the load of the seed, with the small thresholds,
// so that the server makes checkpoints, and a stop with SIGTERM. The mark of
// each event of the history is the number of the operations of the
// recording when the harness recorded the event.
//
// Then the harness rebuilds the disk that a crash leaves at every boundary
// of the recording, and starts the WAL and the State Machine on it, as the
// server does when it starts. It checks the stop, the history at the
// boundary against the committed entries (TX-1, TX-2, TX-4, and the writes
// of each batch), the replay of the committed entries from the empty state
// against the state that the start built, the committed state (TX-5), the
// keys that the committed entries removed in that state, and the leader
// times.

// crashServerLogLayer is the name of the Journal of a crash point run on a
// server.
const crashServerLogLayer = "server-recording"

// crashDataDir is the data directory of a crash scenario on a server, on its
// disk in memory.
const crashDataDir = "/data"

// crashTxLoad returns the load of a crash scenario on a server: the setup,
// and the first requests of the first workers of the load of the seed, so
// that the recording stays short.
func crashTxLoad(s Seed) txLoad {
	l := newTxLoad(s)
	l.workers = l.workers[:min(2, len(l.workers))]
	for w := range l.workers {
		l.workers[w].ops = l.workers[w].ops[:min(8, len(l.workers[w].ops))]
	}
	return l
}

// recordingDisk returns a disk in memory that records each write and each
// sync, for a server process. The function that it returns writes the
// recording to the file at path. When marks is not "", the process answers
// on the Unix socket at that path, as serverSpec says.
func recordingDisk(path, marks string) (vfs.FS, func() error, error) {
	rec := vfs.NewRecording(vfs.NewMem())
	if marks != "" {
		ln, err := net.Listen("unix", marks)
		if err != nil {
			return nil, nil, fmt.Errorf("listen on the socket of the marks: %w", err)
		}
		//testcheck:allow the server process tells the marks to the harness while the server runs
		go serveMarks(ln, rec)
	}
	finish := func() error {
		b, err := rec.MarshalJSON()
		if err != nil {
			return fmt.Errorf("encode the recording of the disk: %w", err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			return fmt.Errorf("write the recording of the disk: %w", err)
		}
		return nil
	}
	return rec, finish, nil
}

// serveMarks takes one connection on ln, and answers each byte on it with
// the number of the operations of rec so far, until the connection ends. A
// failure ends the connection, and the harness, which waits for the answer,
// gets the error of its read: the process has no caller for it.
func serveMarks(ln net.Listener, rec *vfs.Recording) {
	conn, err := ln.Accept()
	if err = errors.Join(err, ln.Close()); err != nil {
		if conn != nil {
			err = errors.Join(err, conn.Close())
		}
		failChild(fmt.Errorf("take the connection of the marks: %w", err))
	}
	var b [8]byte
	for {
		if _, err := io.ReadFull(conn, b[:1]); err != nil {
			// The harness closed the connection.
			if cerr := conn.Close(); cerr != nil {
				failChild(fmt.Errorf("close the connection of the marks: %w", cerr))
			}
			return
		}
		binenc.LittleEndian.PutUint64(b[:], uint64(len(rec.Ops())))
		if _, err := conn.Write(b[:]); err != nil {
			failChild(fmt.Errorf("answer the harness with a mark: %w", err))
		}
	}
}

// marks reads the marks of a server process through its socket. Its
// method mark runs with the mutex of the recorder held.
type marks struct {
	conn net.Conn
	// last is the last mark, and err the first error of a read.
	last int
	err  error
}

func (m *marks) mark() int {
	if m.err != nil {
		return m.last
	}
	var b [8]byte
	if _, err := m.conn.Write(b[:1]); err != nil {
		m.err = fmt.Errorf("ask the server process for a mark: %w", err)
		return m.last
	}
	if _, err := io.ReadFull(m.conn, b[:]); err != nil {
		m.err = fmt.Errorf("read a mark of the server process: %w", err)
		return m.last
	}
	m.last = int(binenc.LittleEndian.Uint64(b[:]))
	return m.last
}

// serverScenario is the record of a crash scenario on a server.
type serverScenario struct {
	disk *vfs.Recording
	// rec holds the history, with the marks.
	rec *recorder
	// commits are the epoch-grouped global committed entries of the scenario.
	commits        []Commit
	commitsByShard map[string][]Commit
	frames         []commitlog.FrameEntry
}

// recordServerScenario runs the crash scenario on a server of the seed s in
// the directory dir. Each server process turns on the defects. It returns
// the scenario, or the violations of the stop of a server that did not run
// the scenario to its end.
func recordServerScenario(ctx context.Context, dir string, s Seed, defects []string) (_ *serverScenario, _ []Violation, err error) {
	sockets, err := socketDir()
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(sockets)) }()
	keep := filepath.Join(dir, removedWALDir)
	if err := os.Mkdir(keep, 0o755); err != nil {
		return nil, nil, fmt.Errorf("make the directory of the removed WAL segments: %w", err)
	}
	recording := filepath.Join(dir, "recording.json")
	spec := serverSpec{
		Args: serverArgs(crashDataDir), KeepWAL: keep, SmallThresholds: true,
		Record: recording, Marks: filepath.Join(sockets, "marks.sock"),
	}
	var ctl *controlSocket
	if len(defects) > 0 {
		ctl, err = listenControl()
		if err != nil {
			return nil, nil, err
		}
		defer func() { err = errors.Join(err, ctl.close()) }()
	}
	p, err := startServer(ctx, dir, "life-0.spec.json", spec, ctl)
	if err != nil {
		return nil, nil, err
	}
	sc := &serverScenario{rec: &recorder{}}
	var loadErr error
	if p.addr != "" {
		var afterSetup func() error
		if len(defects) > 0 {
			afterSetup = func() error {
				for _, d := range defects {
					if _, derr := p.control.do(controlRequest{Op: "defect", Name: d, On: true}); derr != nil {
						return derr
					}
				}
				return nil
			}
		}
		loadErr = recordServerLoad(ctx, p.addr, spec.Marks, s, sc.rec, afterSetup)
	}
	stop, err := endServer(p, dir, 0, syscall.SIGTERM)
	if err = errors.Join(loadErr, err); err != nil {
		return nil, nil, err
	}
	if vs := CheckStop(stop); len(vs) > 0 {
		return nil, vs, nil
	}
	data, err := os.ReadFile(recording)
	if err != nil {
		return nil, nil, fmt.Errorf("read the recording of the disk of the server: %w", err)
	}
	sc.disk = &vfs.Recording{}
	if err := sc.disk.UnmarshalJSON(data); err != nil {
		return nil, nil, fmt.Errorf("decode the recording of the disk of the server: %w", err)
	}
	final, err := sc.disk.Crash(len(sc.disk.Ops()), vfs.KeepUnsynced)
	if err != nil {
		return nil, nil, fmt.Errorf("rebuild the disk of the server at its end: %w", err)
	}
	commits, byShard, frames, err := readAllCommits(ctx, final, keep)
	if err != nil {
		return nil, nil, err
	}
	sc.commits, sc.commitsByShard, sc.frames = commits, byShard, frames
	return sc, nil, nil
}

// recordServerLoad runs the load of the crash scenario of the seed s on the
// server at addr, and records the history in rec with the marks from the
// socket at the path marksPath.
func recordServerLoad(ctx context.Context, addr, marksPath string, s Seed, rec *recorder, afterSetup func() error) (err error) {
	conn, err := net.Dial("unix", marksPath)
	if err != nil {
		return fmt.Errorf("connect to the socket of the marks: %w", err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	m := &marks{conn: conn}
	rec.mark = m.mark
	plan := crashTxLoad(s)
	driver := len(plan.workers)
	if err := sendAll(ctx, addr, EntryGRPC, 0, driver, plan.setup, rec); err != nil {
		return err
	}
	for _, ev := range rec.history() {
		if ev.Type != typeInvoke && ev.Type != typeStep && ev.Type != string(OK) {
			return fmt.Errorf("the setup of the crash scenario did not succeed: %s", ev.Error)
		}
	}
	if afterSetup != nil {
		if err := afterSetup(); err != nil {
			return err
		}
	}
	err = runTxWorkers(ctx, addr, 0, plan.workers, rec)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return errors.Join(err, m.err)
}

// readAllCommits reads every committed entry of the WAL of the crash
// scenario, from the first entry: the segments that the WAL removed, which
// are in the directory removed of the disk of the operating system, and the
// segments of the WAL on the disk disk.
func readAllCommits(ctx context.Context, disk vfs.FS, removed string) (_ []Commit, _ map[string][]Commit, _ []commitlog.FrameEntry, err error) {
	copied := vfs.NewMem()
	const into = "/wal"
	if err := copied.Mkdir(into); err != nil {
		return nil, nil, nil, err
	}
	entries, err := os.ReadDir(removed)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list the removed WAL segments: %w", err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(removed, e.Name()))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("read the removed WAL segment %s: %w", e.Name(), err)
		}
		if err := writeMem(copied, filepath.Join(into, e.Name()), data); err != nil {
			return nil, nil, nil, err
		}
	}
	walDir := filepath.Join(crashDataDir, serverWALDir)
	names, err := disk.List(walDir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list the WAL of the server: %w", err)
	}
	for _, name := range names {
		if !strings.HasSuffix(name, walSuffix) {
			continue
		}
		data, err := vfs.ReadFile(disk, filepath.Join(walDir, name))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("read the WAL segment %s: %w", name, err)
		}
		if err := writeMem(copied, filepath.Join(into, name), data); err != nil {
			return nil, nil, nil, err
		}
	}
	cl, err := commitlog.Open(copied, into, commitlog.Options{})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open the CommitLog of the crash scenario from its first entry: %w", err)
	}
	defer func() {
		if cerr := cl.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the copy of the CommitLog: %w", cerr))
		}
	}()
	var frames []commitlog.FrameEntry
	if err := cl.ScanFrames(ctx, func(fes []commitlog.FrameEntry) error {
		frames = append(frames, fes...)
		return nil
	}); err != nil {
		return nil, nil, nil, fmt.Errorf("scan frames of the crash scenario: %w", err)
	}
	byShard := make(map[string][]Commit, len(node.AllShardIDs()))
	for _, sid := range node.AllShardIDs() {
		c := &collector{}
		if err := cl.ScanShard(ctx, sid, c.Apply); err != nil {
			return nil, nil, nil, fmt.Errorf("read the committed entries of shard %q of the crash scenario: %w", sid, err)
		}
		byShard[sid] = c.commits
	}
	globalCommits, _, _, _, err := buildEpochCommits(frames)
	if err != nil {
		return nil, nil, nil, err
	}
	return globalCommits, byShard, frames, nil
}

// writeMem writes a new file with data to the disk in memory m.
func writeMem(m *vfs.Mem, name string, data []byte) error {
	f, err := m.Create(name)
	if err != nil {
		return err
	}
	_, werr := f.WriteAt(data, 0)
	return errors.Join(werr, f.Close())
}

// runServerCrashPoints records the crash scenario on a server of the seed s,
// and checks a crash at each boundary of its recording, parallel at a time.
// Each server process turns on the defects. It returns the record of the
// run, and the number of crash points. A run that finds a violation is kept
// in its directory under root.
func runServerCrashPoints(ctx context.Context, root string, s Seed, parallel int, defects []string) (*Result, int, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, 0, fmt.Errorf("make the directory of the runs: %w", err)
	}
	dir, err := os.MkdirTemp(root, fmt.Sprintf("%s-seed-%s-", crashServerLogLayer, s))
	if err != nil {
		return nil, 0, fmt.Errorf("make the directory of the run: %w", err)
	}
	res := &Result{Seed: s, LogLayer: crashServerLogLayer, Scenes: Scenes{}}
	points, err := checkServerCrashes(ctx, dir, s, parallel, defects, res)
	if err != nil {
		res.Kept = dir
		if kerr := res.Keep(dir); kerr != nil {
			err = errors.Join(err, kerr)
		}
		return nil, 0, fmt.Errorf("the crash points on a server of the seed %s, kept in %s: %w", s, dir, err)
	}
	if len(res.Violations) == 0 {
		if err := os.RemoveAll(dir); err != nil {
			return nil, 0, fmt.Errorf("remove the directory of the run: %w", err)
		}
		return res, points, nil
	}
	res.Kept = dir
	if err := res.Keep(dir); err != nil {
		return nil, 0, fmt.Errorf("keep the crash points on a server of the seed %s in %s: %w", s, dir, err)
	}
	return res, points, nil
}

// checkServerCrashes records the crash scenario of the seed s in the
// directory dir, checks each crash point, and adds the record to res. It
// returns the number of crash points.
func checkServerCrashes(ctx context.Context, dir string, s Seed, parallel int, defects []string, res *Result) (int, error) {
	sc, stopped, err := recordServerScenario(ctx, dir, s, defects)
	if err != nil {
		return 0, fmt.Errorf("record the crash scenario: %w", err)
	}
	if sc == nil {
		res.Violations = append(res.Violations, stopped...)
		return 0, nil
	}
	res.History, res.Commits = sc.rec.history(), sc.commits
	ops := sc.disk.Ops()
	points := len(ops) + 1
	type outcome struct {
		vs     []Violation
		scenes Scenes
	}
	outs := make([]outcome, points)
	err = testworkers.EachOn(parallel, points, func(b int) error {
		fate := fateAt(s, b)
		vs, scenes, err := checkServerCrash(ctx, sc, b, fate)
		where := fmt.Sprintf("crash at boundary %d of %d, after %s, with the fate %q", b, len(ops), opBefore(ops, b), fate.name)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		for i := range vs {
			vs[i].Message = where + ": " + vs[i].Message
		}
		outs[b] = outcome{vs, scenes}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, o := range outs {
		res.Violations = append(res.Violations, o.vs...)
		res.Scenes.Add(o.scenes)
	}
	return points, nil
}

// checkServerCrash rebuilds the disk that a crash at the boundary b of the
// scenario leaves, with the fate f, starts the WAL and the State Machine on
// it as the server does, and checks them. It returns the violations and the
// scenes. It returns an error only when it cannot check the crash, which is
// a defect in the harness.
func checkServerCrash(ctx context.Context, sc *serverScenario, b int, f crashFate) (_ []Violation, _ Scenes, err error) {
	crashed, err := sc.disk.Crash(b, f.crash())
	if err != nil {
		return nil, nil, err
	}
	// The start runs on a recording of the disk after the crash, so that
	// the harness sees the cut of a torn tail.
	disk := vfs.NewRecording(crashed)
	stopped := func(format string, args ...any) ([]Violation, Scenes, error) {
		return CheckStop(Stop{Stopped: true, Cause: fmt.Sprintf(format, args...)}), Scenes{}, nil
	}
	// A server makes its data directory and shards directory when they do not exist.
	if _, err := disk.Stat(crashDataDir); errors.Is(err, fs.ErrNotExist) {
		if err := disk.Mkdir(crashDataDir); err != nil {
			return stopped("the data directory could not be made after the crash: %v", err)
		}
	}
	shardsRoot := filepath.Join(crashDataDir, serverShardsDir)
	if _, err := disk.Stat(shardsRoot); errors.Is(err, fs.ErrNotExist) {
		if err := disk.Mkdir(shardsRoot); err != nil {
			return stopped("the shards directory could not be made after the crash: %v", err)
		}
	}
	cl, err := commitlog.Open(disk, filepath.Join(crashDataDir, serverWALDir), commitlog.Options{})
	if err != nil {
		return stopped("the CommitLog did not open after the crash: %v", err)
	}
	var closeLogs []journal.Log
	defer func() {
		for _, sl := range closeLogs {
			if cerr := sl.Close(); cerr != nil && !errors.Is(cerr, journal.ErrClosed) {
				err = errors.Join(err, fmt.Errorf("close the shard log: %w", cerr))
			}
		}
		if cerr := cl.Close(); cerr != nil && !errors.Is(cerr, journal.ErrClosed) {
			err = errors.Join(err, fmt.Errorf("close the CommitLog: %w", cerr))
		}
	}()
	scenes := Scenes{}
	for _, op := range disk.Ops() {
		if op.Kind == vfs.OpTruncate && strings.HasSuffix(op.Path, walSuffix) {
			scenes[SceneTornTailCut]++
		}
	}

	var recoveredFrames []commitlog.FrameEntry
	if err := cl.ScanFrames(ctx, func(fes []commitlog.FrameEntry) error {
		recoveredFrames = append(recoveredFrames, fes...)
		return nil
	}); err != nil {
		return stopped("scan CommitLog frames after the crash: %v", err)
	}

	var vs []Violation
	committedByShard := make(map[string][]Commit, len(node.AllShardIDs()))
	liveLayers := make(map[string]Model, len(node.AllShardIDs()))
	liveStates := make(map[string]State, len(node.AllShardIDs()))
	for _, sid := range node.AllShardIDs() {
		sl, serr := cl.Shard(sid)
		if serr != nil {
			return stopped("shard %q log did not open after the crash: %v", sid, serr)
		}
		closeLogs = append(closeLogs, sl)

		m, merr := openMachine(disk, node.ShardDir(crashDataDir, sid), nil)
		if merr != nil {
			return stopped("shard %q state machine did not open after the crash: %v", sid, merr)
		}
		opened, oerr := readOpened(m.tables, m.streams)
		if oerr != nil {
			return stopped("shard %q table / state layer could not be read after the crash: %v", sid, errors.Join(oerr, m.Close()))
		}
		c := &walCollector{applied: m.AppliedLSN()}
		if rerr := runUntil(ctx, sl, c); rerr != nil {
			return stopped("shard %q WAL did not pass its committed entries after LSN %d: %v", sid, m.AppliedLSN(), errors.Join(rerr, m.Close()))
		}
		committed := sl.CommittedLSN()
		recShard := sc.commitsByShard[sid]
		if int(committed) > len(recShard) {
			_ = m.Close()
			return append(vs, Violation{Check: CheckNameHistory, Invariant: "TX-1", Message: fmt.Sprintf("shard %q WAL after the crash has entries up to LSN %d, and the scenario committed %d", sid, committed, len(recShard))}), scenes, nil
		}
		prefix := recShard[:committed]
		for _, cm := range c.commits {
			if want := prefix[cm.LSN-1]; string(cm.Data) != string(want.Data) {
				vs = append(vs, Violation{Check: CheckNameHistory, Invariant: "TX-2", Message: fmt.Sprintf("shard %q WAL after the crash has another entry at LSN %d than committed", sid, cm.LSN)})
			}
		}
		r := &serverRestart{m: m.Machine}
		var rerr error
		if m.AppliedLSN() < committed {
			rerr = runUntil(ctx, sl, r)
		}
		state, stErr := stateOf(m.Machine)
		layers, lyErr := m.layers()
		if jerr := errors.Join(stErr, lyErr, m.Close()); jerr != nil {
			return stopped("shard %q state machine failed after the crash: %v", sid, jerr)
		}
		if rerr != nil {
			return stopped("shard %q state machine did not apply committed entries after the crash: %v", sid, rerr)
		}
		replay, rpErr := replayCommits(ctx, prefix)
		if rpErr != nil {
			return nil, nil, rpErr
		}
		committedByShard[sid] = prefix
		liveLayers[sid] = layers
		liveStates[sid] = state
		vs = append(vs, CheckReplay(state, []Replay{replay})...)
		vs = append(vs, CheckRemovedKeys(prefix, state, layers)...)
		vs = append(vs, CheckOpened(prefix, opened)...)
		vs = append(vs, CheckLeaderTime(prefix)...)
	}

	// Reconstruct the epoch-grouped global commits corresponding to recovered
	// shard LSNs by taking frames up to each shard's surviving CommittedLSN.
	var survivingFrames []commitlog.FrameEntry
	for _, fe := range sc.frames {
		if int(fe.LSN) <= len(committedByShard[fe.ShardID]) {
			survivingFrames = append(survivingFrames, fe)
		}
	}
	globalCommits, shardOf, _, _, err := buildEpochCommits(survivingFrames)
	if err != nil {
		return nil, nil, err
	}

	// Verify SH-4: every recovered WAL frame entry matches sc.commitsByShard
	// and no recovered shard entry exceeds committed prefix.
	for _, fe := range recoveredFrames {
		recShard := sc.commitsByShard[fe.ShardID]
		if int(fe.LSN) == 0 || int(fe.LSN) > len(recShard) || string(fe.Data) != string(recShard[fe.LSN-1].Data) {
			vs = append(vs, shardViolation("SH-4", "recovered WAL frame entry (%q, LSN %d) does not match committed scenario entry", fe.ShardID, fe.LSN))
		}
	}

	h := sc.rec.prefix(b)
	ops, err := Ops(h)
	if err != nil {
		return nil, nil, fmt.Errorf("read the history: %w", err)
	}
	tc, err := checkTransactionsMulti(ops, globalCommits, shardOf)
	if err != nil {
		return nil, nil, fmt.Errorf("check the history: %w", err)
	}
	vs = append(vs, tc.violations...)
	vs = append(vs, CheckCatalogSync(survivingFrames, ops)...)
	if _, found := liveLayers[shardmap.MetaID].Tables[string(keyspace.ShardMapKey())]; found {
		vs = append(vs, CheckShardPlacement(liveLayers, committedByShard)...)
	}
	merged, mergeVs := mergeShardLayers(liveLayers)
	vs = append(vs, mergeVs...)
	vs = append(vs, CheckState(merged)...)
	scenes.Add(CountScenes(h, globalCommits))
	return vs, scenes, nil
}

// replayCommits applies commits to a new State Machine, from the empty
// state, and returns the replay. A refused entry ends the replay, and the
// replay has its error.
func replayCommits(ctx context.Context, commits []Commit) (_ Replay, err error) {
	m, err := newMachine()
	if err != nil {
		return Replay{}, err
	}
	defer func() {
		if cerr := m.Close(); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}()
	replay := Replay{Path: PathEmpty}
	for _, c := range commits {
		if err := ctx.Err(); err != nil {
			return Replay{}, err
		}
		if aerr := m.Apply(c.LSN, c.Data); aerr != nil {
			replay.Error = aerr.Error()
			break
		}
	}
	if replay.State, err = stateOf(m.Machine); err != nil {
		return Replay{}, err
	}
	return replay, nil
}

// walCollector is a State Machine that records each committed entry after
// the LSN at which it starts, and keeps no state.
type walCollector struct {
	// The goroutine of Run writes these fields. The check reads them after
	// Run returns.
	applied logentry.LSN
	commits []Commit
}

func (c *walCollector) AppliedLSN() logentry.LSN { return c.applied }

func (c *walCollector) Apply(lsn logentry.LSN, data []byte) error {
	c.commits = append(c.commits, Commit{LSN: lsn, Data: append([]byte(nil), data...)})
	c.applied = lsn
	return nil
}

// serverRestart is the State Machine of a start of a server after a crash:
// it starts at the root of its durable state, and applies the entries after
// it.
type serverRestart struct {
	m *statemachine.Machine
}

func (r *serverRestart) AppliedLSN() logentry.LSN { return r.m.AppliedLSN() }

func (r *serverRestart) Apply(lsn logentry.LSN, data []byte) error { return r.m.Apply(lsn, data) }
