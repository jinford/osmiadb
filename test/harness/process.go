package harness

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// A run in child processes runs the DB on the WAL in child processes of the
// test binary, one after the other, on one data directory. Each child process
// is one life of the DB: it starts on the data directory, and ends, or stops
// itself as the server does. It writes the log lines of the server to its
// stdout. The harness checks the exit code and the log lines of each life
// with CheckStop, and checks the history and the replay after the last life
// that read back the committed entries.
//
// The TestMain of a package whose tests call RunProcess calls ChildMain
// first:
//
//	func TestMain(m *testing.M) {
//		harness.ChildMain()
//		os.Exit(m.Run())
//	}

// ProcessLogLayer is the name of the Log Layer of a run in child processes.
const ProcessLogLayer = "wal"

// Life is one life of the DB in a run in child processes.
type Life struct {
	// Load says that the life runs the load of the seed on the empty data
	// directory. Only the first life can have it. The history of the run is
	// the history of this life. A life without Load reads back every
	// committed entry, and applies the entries to a new State Machine, as a
	// server does when it starts.
	Load bool
	// Foreign holds the bytes of entries that a life with Load appends after
	// the load, as another build of the DB does. The State Machine of the
	// life does not apply them, and the history does not have them.
	Foreign [][]byte
	// TornTail says that a life with Load appends one more entry after the
	// load and Foreign, and that the harness then cuts the write of that
	// entry in the middle, as a crash during the write does. The outcome of
	// the entry is unknown in the history.
	TornTail bool
	// StateOnDisk says that the State Machine of the life keeps its two
	// layers on the disk of the life, in a new directory of its own. Without
	// it, the layers are in memory. At its end, the life closes the State
	// Machine, which makes the layers durable, opens it again on the layers,
	// and reads the state of the life from them.
	StateOnDisk bool
	// Disk holds the faults of the disk of the life: of the WAL, and of the
	// layers of a life with StateOnDisk. They need the test-only build.
	Disk []DiskFault
	// Before changes the data directory dir before the life starts, as a
	// fault of the disk does. It can be nil.
	Before func(dir string) error
	// Want is the event of the case where the DB stops in this life, or ""
	// when the life must end without a stop.
	Want string
}

// The classes of the operations of a DiskFault.
const (
	// DiskWrite is a write to a file, or a change of its size.
	DiskWrite = "write"
	// DiskSync is a sync of a file or of a directory.
	DiskSync = "fsync"
	// DiskRead is a read from a file.
	DiskRead = "read"
)

// DiskFault is a fault of the disk of a life: one operation of the class Op
// fails with Errno. The operation is the one after the first After
// operations of the class on the files whose names contain File. The name of
// an open file is the name with which it was opened, also after a rename.
// Only that operation fails, so that a second try of it succeeds.
type DiskFault struct {
	Op    string        `json:"op"`
	File  string        `json:"file"`
	After int           `json:"after"`
	Errno syscall.Errno `json:"errno"`
}

// ProcessConfig is the configuration of a run in child processes.
type ProcessConfig struct {
	Seed Seed
	// Root is the directory that holds the directories of the runs, on the
	// disk of the operating system.
	Root string
	// Lives are the lives of the DB, in order.
	Lives []Life
}

// childEnv names the environment variable that makes a test binary run one
// life as a child process. Its value is the path of the file of the life.
const childEnv = "OSMIA_HARNESS_CHILD"

// childFailed is the exit code of a child process that could not run its
// life, which is a defect in the harness or in its environment. The child
// process writes why to its stderr.
const childFailed = 3

// childLimit is the longest time that a life runs.
const childLimit = 2 * time.Minute

// childSpec is what a child process runs. The parent writes it to a file.
type childSpec struct {
	Seed     Seed        `json:"seed"`
	Data     string      `json:"data"`
	Load     bool        `json:"load"`
	Foreign  [][]byte    `json:"foreign,omitempty"`
	TornTail bool        `json:"torn_tail,omitempty"`
	Disk     []DiskFault `json:"disk,omitempty"`
	// State is the directory of the layers of the State Machine, or "" for
	// layers in memory.
	State string `json:"state,omitempty"`
	// History is the file of the history, which a life with Load writes
	// when it ends or stops.
	History string `json:"history"`
	// Out is the file of the record of a life that ends.
	Out string `json:"out"`
}

// lifeRecord is the record of a life that ended without a stop.
type lifeRecord struct {
	// Live is the state that the State Machine of a life with Load built.
	Live *State `json:"live,omitempty"`
	// Commits and Replay are what a life without Load read back.
	Commits []Commit `json:"commits,omitempty"`
	Replay  *Replay  `json:"replay,omitempty"`
	// Layers is the content of the two layers of the State Machine of the
	// life, in the state Live or in the state of Replay.
	Layers *Model `json:"layers,omitempty"`
	// Cut is where the harness cuts the write of the last entry of a life
	// with TornTail.
	Cut *tailCut `json:"cut,omitempty"`
}

// tailCut is the place of a write that the harness cuts: the size to which
// it cuts the file Name of the data directory.
type tailCut struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// check returns an error when the configuration cannot run.
func (cfg ProcessConfig) check() error {
	if len(cfg.Lives) == 0 {
		return errors.New("a run in child processes needs at least one life")
	}
	for i, life := range cfg.Lives {
		if life.Load && i > 0 {
			return fmt.Errorf("life %d has Load, and only the first life runs the load", i)
		}
		if !life.Load && (len(life.Foreign) > 0 || life.TornTail) {
			return fmt.Errorf("life %d has Foreign or TornTail without Load", i)
		}
		for _, f := range life.Disk {
			if f.Op != DiskWrite && f.Op != DiskSync && f.Op != DiskRead {
				return fmt.Errorf("life %d has a fault of the disk with the class %q; the classes are %s, %s, and %s", i, f.Op, DiskWrite, DiskSync, DiskRead)
			}
		}
		if len(life.Disk) > 0 && !diskFaultsBuilt {
			return fmt.Errorf("life %d has faults of the disk, which need the test-only build; run the tests with -tags osmiatest", i)
		}
		if life.Want != "" && !stopEvents[life.Want] {
			return fmt.Errorf("life %d expects a stop with the event %q, which is not the event of a case where the DB stops", i, life.Want)
		}
	}
	return nil
}

// RunProcess runs the lives of cfg in child processes, checks the record of
// the run, and returns it. Result.Stop is the stop of the first life that
// expects a stop or that stopped, or of the last life when no life did.
// Each life adds the violations of its own stop. A run that finds a
// violation keeps its record, its data directory, and the output of each
// life in its directory under cfg.Root. Result.Kept names that directory.
//
// RunProcess returns an error when it cannot run the lives or check them,
// which is a defect in the harness or in its environment. Then it also keeps
// the directory of the run, and the error names it.
func RunProcess(ctx context.Context, cfg ProcessConfig) (*Result, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.Root, 0o755); err != nil {
		return nil, fmt.Errorf("make the directory of the runs: %w", err)
	}
	dir, err := os.MkdirTemp(cfg.Root, fmt.Sprintf("%s-process-seed-%s-", ProcessLogLayer, cfg.Seed))
	if err != nil {
		return nil, fmt.Errorf("make the directory of the run: %w", err)
	}
	res := &Result{Seed: cfg.Seed, LogLayer: ProcessLogLayer}
	if err := runLives(ctx, cfg, dir, res); err != nil {
		res.Kept = dir
		if kerr := res.Keep(dir); kerr != nil {
			err = errors.Join(err, kerr)
		}
		return nil, fmt.Errorf("run the seed %s in child processes, kept in %s: %w", cfg.Seed, dir, err)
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

// runLives runs each life, and checks the record.
func runLives(ctx context.Context, cfg ProcessConfig, dir string, res *Result) error {
	dataDir := filepath.Join(dir, "data")
	if err := os.Mkdir(dataDir, 0o755); err != nil {
		return fmt.Errorf("make the data directory: %w", err)
	}
	historyPath := filepath.Join(dir, fileHistory)
	var (
		// live is the state of the life with Load, when it ended, and
		// liveLayers is the content of its layers.
		live       *State
		liveLayers *Model
		liveLife   int
		// read is the record of the last life that read back the entries
		// and ended.
		read     *lifeRecord
		readLife int
		// stopSet says that res.Stop holds the stop of a life.
		stopSet bool
	)
	for i, life := range cfg.Lives {
		if life.Before != nil {
			if err := life.Before(dataDir); err != nil {
				return fmt.Errorf("change the data directory before life %d: %w", i, err)
			}
		}
		spec := childSpec{
			Seed: cfg.Seed, Data: dataDir, Load: life.Load, Foreign: life.Foreign, TornTail: life.TornTail, Disk: life.Disk,
			History: historyPath, Out: filepath.Join(dir, fmt.Sprintf("life-%d.json", i)),
		}
		if life.StateOnDisk {
			spec.State = filepath.Join(dir, fmt.Sprintf("state-%d", i))
		}
		stop, rec, err := runChild(ctx, dir, i, spec)
		if err != nil {
			return err
		}
		stop.Want = life.Want
		res.Violations = append(res.Violations, lifeViolations(i, CheckStop(stop))...)
		if !stopSet && (life.Want != "" || stop.Stopped || i == len(cfg.Lives)-1) {
			res.Stop, stopSet = stop, true
		}
		if rec == nil {
			continue
		}
		if !life.Load {
			read, readLife = rec, i
			continue
		}
		live, liveLayers, liveLife = rec.Live, rec.Layers, i
		if rec.Cut != nil {
			if err := os.Truncate(filepath.Join(dataDir, rec.Cut.Name), rec.Cut.Size); err != nil {
				return fmt.Errorf("cut the write of the last entry of life %d: %w", i, err)
			}
		}
	}

	if cfg.Lives[0].Load {
		h, err := readHistoryFile(historyPath)
		if err != nil {
			return err
		}
		res.History = h
	}
	if read != nil {
		res.Commits = read.Commits
		res.Replays = []Replay{*read.Replay}
		// After a stop of the life with Load, the state of the run is the
		// state that the restart built.
		state := read.Replay.State
		if live != nil {
			res.Live, state = *live, *live
		}
		ops, err := Ops(res.History)
		if err != nil {
			return fmt.Errorf("read the history: %w", err)
		}
		hv, err := CheckHistory(ops, res.Commits, state)
		if err != nil {
			return fmt.Errorf("check the history: %w", err)
		}
		res.Violations = append(res.Violations, hv...)
		if live != nil {
			res.Violations = append(res.Violations, CheckReplay(*live, res.Replays)...)
			res.Layers = *liveLayers
			res.Violations = append(res.Violations, lifeViolations(liveLife, CheckModel(res.Commits, *live, *liveLayers))...)
		}
		res.Violations = append(res.Violations, lifeViolations(readLife, CheckModel(res.Commits, read.Replay.State, *read.Layers))...)
		res.Violations = append(res.Violations, CheckLeaderTime(res.Commits)...)
	} else if live != nil {
		res.Live, res.Layers = *live, *liveLayers
	}
	res.Scenes = CountScenes(res.History, res.Commits)
	return nil
}

// lifeViolations returns vs with the life i named in each message.
func lifeViolations(i int, vs []Violation) []Violation {
	for k := range vs {
		vs[k].Message = fmt.Sprintf("life %d: %s", i, vs[k].Message)
	}
	return vs
}

// readHistoryFile reads the history that a life with Load wrote. It returns
// no events when the life wrote none, such as after a crash.
func readHistoryFile(path string) ([]Event, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the history of the run: %w", err)
	}
	h, err := ReadHistory(f)
	if cerr := f.Close(); cerr != nil {
		err = errors.Join(err, cerr)
	}
	if err != nil {
		return nil, fmt.Errorf("read the history of the run: %w", err)
	}
	return h, nil
}

// runChild runs life i of spec in a child process, and returns how it ended,
// and its record when it ended without a stop. It keeps the output of the
// child process in dir.
func runChild(ctx context.Context, dir string, i int, spec childSpec) (Stop, *lifeRecord, error) {
	fail := func(format string, args ...any) (Stop, *lifeRecord, error) {
		return Stop{}, nil, fmt.Errorf("life %d: %s", i, fmt.Sprintf(format, args...))
	}
	specPath := filepath.Join(dir, fmt.Sprintf("life-%d.spec.json", i))
	b, err := json.Marshal(spec, jsontext.WithIndent("  "))
	if err != nil {
		return fail("encode the life: %v", err)
	}
	if err := os.WriteFile(specPath, b, 0o644); err != nil {
		return fail("write the life: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fail("find the test binary: %v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, childLimit)
	defer cancel()
	// A test binary whose TestMain does not call ChildMain runs no test.
	cmd := exec.CommandContext(ctx, exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), childEnv+"="+specPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	for name, out := range map[string][]byte{"stdout": stdout.Bytes(), "stderr": stderr.Bytes()} {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("life-%d.%s", i, name)), out, 0o644); err != nil {
			return fail("keep the %s of the child process: %v", name, err)
		}
	}
	code := 0
	if runErr != nil {
		ee, ok := errors.AsType[*exec.ExitError](runErr)
		if !ok || ee.ExitCode() < 0 {
			return fail("the child process did not exit: %v; its stderr: %s", runErr, stderr.String())
		}
		code = ee.ExitCode()
	}
	if code == childFailed {
		return fail("the child process could not run the life: %s", strings.TrimSpace(stderr.String()))
	}
	lines, err := ParseLogLines(stdout.Bytes())
	if err != nil {
		return fail("the stdout of the child process is not log lines; the TestMain of the test binary must call harness.ChildMain: %v", err)
	}
	stop := Stop{Stopped: code != 0, ExitCode: code, Lines: lines}
	if code != 0 {
		stop.Cause = fmt.Sprintf("the child process of life %d exited with the code %d; its stderr: %s", i, code, strings.TrimSpace(stderr.String()))
		return stop, nil, nil
	}
	out, err := os.ReadFile(spec.Out)
	if err != nil {
		return fail("the child process ended, and wrote no record of the life; the TestMain of the test binary must call harness.ChildMain: %v", err)
	}
	var rec lifeRecord
	if err := json.Unmarshal(out, &rec); err != nil {
		return fail("decode the record of the life: %v", err)
	}
	if rec.Layers == nil || spec.Load && rec.Live == nil || !spec.Load && (rec.Replay == nil || rec.Live != nil) {
		return fail("the record of the life does not have the states of a life with Load %t", spec.Load)
	}
	return stop, &rec, nil
}
