package harness

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/config"
	"github.com/osmiadb/osmia/internal/gen/defs/events"
	"github.com/osmiadb/osmia/internal/gen/defs/serverexitcodes"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/server"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// A server process is a child process of the test binary that runs the code
// of the server, as the osmia binary does, on the settings that the harness
// gives. The load reaches it only through the public entries, on the address
// of its line of server_started.
//
// The server runs in a child process of the test binary, and not in the
// osmia binary, so that the code of the harness runs in the process of the
// server: it gives the server what server.Deps takes, such as the clock, as
// the lives of the runs in child processes give the WAL the disk of the
// harness.

// serverEnv names the environment variable that makes a test binary run the
// server as a child process. Its value is the path of the file of the
// serverSpec.
const serverEnv = "OSMIA_HARNESS_SERVER"

// serverSpec is what a server process runs. The parent writes it to a file.
type serverSpec struct {
	// Args are the settings of the server, as the command line of osmia
	// gives them.
	Args []string `json:"args"`
	// KeepWAL is the directory to which the disk of the server moves each
	// segment that the WAL of the data directory removes. "" keeps none.
	KeepWAL string `json:"keep_wal,omitempty"`
	// SmallThresholds turns on the small thresholds of the test-only build.
	// The release build has none.
	SmallThresholds bool `json:"small_thresholds,omitempty"`
}

// runServer runs the server of the spec in the file at path, as the osmia
// binary does, and returns the exit code of the process. A stop of the
// server ends the process in its Halter.
func runServer(path string) serverexitcodes.Item {
	b, err := os.ReadFile(path)
	if err != nil {
		failChild(fmt.Errorf("read the settings of the server: %w", err))
	}
	var spec serverSpec
	if err := json.Unmarshal(b, &spec, json.RejectUnknownMembers(true)); err != nil {
		failChild(fmt.Errorf("decode the settings of the server: %w", err))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	cfg, err := config.Load(spec.Args, func(string) (string, bool) { return "", false }, os.ReadFile)
	if err != nil {
		return startupFailed(ctx, logging.New(os.Stdout, slog.LevelInfo), err)
	}
	testport.SetSmallThresholds(spec.SmallThresholds)
	var disk vfs.FS
	if spec.KeepWAL != "" {
		disk = keepDisk{FS: vfs.OS{}, wal: filepath.Join(cfg.DataDir, serverWALDir), keep: spec.KeepWAL}
	}
	logger := logging.New(os.Stdout, cfg.LogLevel)
	halter := halt.New(logger, os.Exit)
	err = server.Run(ctx, server.Deps{Config: cfg, Logger: logger, Clock: clock.Real{}, Halt: halter, Disk: disk})
	if _, ok := errors.AsType[*server.StartupError](err); ok {
		return startupFailed(ctx, logger, err)
	} else if err != nil {
		_ = halter.Stop(ctx, err)
		return serverexitcodes.Code1
	}
	return serverexitcodes.Code0
}

// startupFailed writes the line that says that the server did not start
// because of err, and returns the exit code for it.
func startupFailed(ctx context.Context, logger *logging.Logger, err error) serverexitcodes.Item {
	//msgcheck:allow the error of the start names settings and their values, paths, and addresses, as in the osmia binary
	logger.Log(ctx, events.StartupFailed(err.Error()))
	return serverexitcodes.Code3
}

// serverProcess is a server process that the harness started.
type serverProcess struct {
	cmd *exec.Cmd
	// out holds the lines of the stdout of the process.
	out *startedLines
	// stderr holds the stderr of the process, which has no log line.
	stderr bytes.Buffer
	// addr is the address of the line of server_started.
	addr string

	// exited is closed when the process exited, and its output is read.
	// waitErr is the error of the wait, which is set before.
	exited  chan struct{}
	waitErr error
	// limit is the limit of the life of the process, and cancel ends it.
	limit  context.Context
	cancel context.CancelFunc
}

// startServer starts a server process that runs spec, and returns when the
// server wrote its line of server_started. It keeps spec in the file name in
// the directory dir. It returns an error when the process did not start, or
// ended before the line. The process ends at the limit of a life, also when
// the harness does not stop it.
func startServer(ctx context.Context, dir, name string, spec serverSpec) (*serverProcess, error) {
	specPath := filepath.Join(dir, name)
	b, err := json.Marshal(spec, jsontext.WithIndent("  "))
	if err != nil {
		return nil, fmt.Errorf("encode the settings of the server: %w", err)
	}
	if err := os.WriteFile(specPath, b, 0o644); err != nil {
		return nil, fmt.Errorf("write the settings of the server: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the test binary: %w", err)
	}
	//testcheck:allow the limit ends a server process that hangs
	limit, cancel := context.WithTimeout(ctx, childLimit)
	// A test binary whose TestMain does not call ChildMain runs no test.
	cmd := exec.CommandContext(limit, exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), serverEnv+"="+specPath)
	endWithTestBinary(cmd)
	p := &serverProcess{cmd: cmd, out: newStartedLines(), exited: make(chan struct{}), limit: limit, cancel: cancel}
	cmd.Stdout, cmd.Stderr = p.out, &p.stderr
	started := make(chan error, 1)
	//testcheck:allow the harness waits for the exit of the server process while the load runs
	go p.run(started)
	if err := <-started; err != nil {
		cancel()
		return nil, fmt.Errorf("start the server process: %w", err)
	}
	<-p.out.ready
	if p.addr = p.out.address(); p.addr == "" {
		code, _, _ := p.wait()
		return nil, fmt.Errorf("the server process exited with the code %d before its line of server_started; its stdout: %s; its stderr: %s", code, p.out.text(), strings.TrimSpace(p.stderr.String()))
	}
	return p, nil
}

// run starts the process, sends the result of the start to started, and
// waits for the exit of the process.
//
// run keeps one thread of the operating system from the start of the process
// to its exit. The kernel kills the process when the thread that started it
// ends, and the thread of run ends after the process, or with the test
// binary.
func (p *serverProcess) run(started chan<- error) {
	runtime.LockOSThread()
	err := p.cmd.Start()
	started <- err
	if err != nil {
		return
	}
	p.waitErr = p.cmd.Wait()
	p.out.close()
	close(p.exited)
}

// signal sends sig to the process. A process that exited already gets no
// signal, and that is no error.
func (p *serverProcess) signal(sig os.Signal) error {
	if err := p.cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("send %v to the server process: %w", sig, err)
	}
	return nil
}

// wait waits for the exit of the process, and returns its exit code, and
// whether SIGKILL ended it. It returns an error when the process did not
// exit, or when the limit of its life ended it.
func (p *serverProcess) wait() (code int, killed bool, err error) {
	<-p.exited
	defer p.cancel()
	if p.waitErr == nil {
		return 0, false, nil
	}
	ee, ok := errors.AsType[*exec.ExitError](p.waitErr)
	if !ok || p.limit.Err() != nil {
		return 0, false, fmt.Errorf("the server process did not exit: %w", p.waitErr)
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL {
		return ee.ExitCode(), true, nil
	}
	if ee.ExitCode() < 0 {
		return 0, false, fmt.Errorf("the server process did not exit: %w", p.waitErr)
	}
	return ee.ExitCode(), false, nil
}

// startedLines is the stdout of a server process. It keeps the lines, and
// closes ready at the line of server_started, or at the end of the output.
type startedLines struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	addr string
	// ready is closed at the line of server_started, or when the output
	// ends. once closes it.
	ready chan struct{}
	once  sync.Once
}

func newStartedLines() *startedLines { return &startedLines{ready: make(chan struct{})} }

// Write keeps b, and looks for the line of server_started in the lines that
// b ends.
func (s *startedLines) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := s.buf.Len()
	s.buf.Write(b)
	if s.addr != "" {
		return len(b), nil
	}
	// The lines that b ends start after the last line break before b.
	data := s.buf.Bytes()
	from := bytes.LastIndexByte(data[:start], '\n') + 1
	for _, line := range bytes.Split(data[from:bytes.LastIndexByte(data, '\n')+1], []byte("\n")) {
		var l struct {
			Event   string `json:"event"`
			Address string `json:"address"`
		}
		if json.Unmarshal(line, &l) == nil && l.Event == events.ServerStarted("", "", nil).Event() && l.Address != "" {
			s.addr = l.Address
			s.once.Do(func() { close(s.ready) })
			break
		}
	}
	return len(b), nil
}

// close tells that the output ended.
func (s *startedLines) close() { s.once.Do(func() { close(s.ready) }) }

// address returns the address of the line of server_started, or "" when the
// output has no such line.
func (s *startedLines) address() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// text returns the output so far.
func (s *startedLines) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
