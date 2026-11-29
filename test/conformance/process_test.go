package conformance

import (
	"bufio"
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
)

// process is a process that a test started. The test observes it only through
// its exit code and the lines that it writes to stderr.
type process struct {
	// dir is the working directory of the process. The test owns it. It holds
	// the default data directory of osmia.
	dir  string
	proc *os.Process

	// exited is closed when the process has exited and its stderr has been
	// read to the end. state and err are set before it is closed.
	exited chan struct{}
	state  *os.ProcessState
	err    error

	mu     sync.Mutex
	stderr []stderrLine
}

// stderrLine is one line that a process wrote to stderr.
type stderrLine struct {
	// text is the line as the process wrote it, without the line break.
	text string
	// fields is the line decoded as a JSON object. It is nil when the line is
	// not a JSON object, such as a line of plain text or a JSON object with a
	// duplicate member name.
	fields map[string]any
}

// startOsmia starts the osmia binary. See startProgram.
func startOsmia(t *testing.T, args, env []string) *process {
	t.Helper()
	return startProgram(t, osmiaPath, args, env)
}

// startOsmiaTest starts the test-only osmia binary. See startProgram.
func startOsmiaTest(t *testing.T, args, env []string) *process {
	t.Helper()
	return startProgram(t, osmiaTestPath, args, env)
}

// startProgram starts the program at path with args, in a new empty working
// directory that the test owns. The process gets only the environment
// variables in env, so the environment of the test run does not change its
// behavior. When the test ends, the process is killed if it still runs.
func startProgram(t *testing.T, path string, args, env []string) *process {
	t.Helper()
	// The directory is removed by a cleanup that t.TempDir registers here.
	// Cleanups run in reverse order, so the process stops before that.
	p := &process{dir: t.TempDir(), exited: make(chan struct{})}
	cmd := exec.Command(path, args...)
	cmd.Dir = p.dir
	// A nil Env inherits the environment of the test run. An empty one does not.
	cmd.Env = append([]string{}, env...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("connect to the stderr of %s: %v", path, err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", path, err)
	}
	p.proc = cmd.Process
	go p.collect(cmd, stderr)
	t.Cleanup(func() { p.stop(t) })
	return p
}

// collect reads stderr line by line until the process closes it, and then
// waits for the process to exit.
func (p *process) collect(cmd *exec.Cmd, stderr io.Reader) {
	var readErr error
	r := bufio.NewReader(stderr)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			p.addLine(bytes.TrimSuffix(b, []byte("\n")))
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = fmt.Errorf("read stderr: %w", err)
			}
			break
		}
	}
	waitErr := cmd.Wait()
	if _, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		waitErr = nil
	}
	p.state = cmd.ProcessState
	p.err = errors.Join(readErr, waitErr)
	close(p.exited)
}

func (p *process) addLine(b []byte) {
	l := stderrLine{text: string(b)}
	if err := json.Unmarshal(b, &l.fields); err != nil {
		l.fields = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stderr = append(p.stderr, l)
}

// wait waits for the process to exit, and returns its exit code. The exit code
// is -1 when a signal ended the process.
func (p *process) wait(t *testing.T) int {
	t.Helper()
	<-p.exited
	if p.err != nil {
		t.Fatalf("observe the process: %v", p.err)
	}
	return p.state.ExitCode()
}

// stderrLines returns the lines that the process has written to stderr so far.
// After wait returns, they are all the lines.
func (p *process) stderrLines() []stderrLine {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.stderr)
}

// stop kills the process if it still runs, and waits for it to exit. When the
// test has failed, it logs the stderr of the process.
func (p *process) stop(t *testing.T) {
	if err := p.proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("kill the process: %v", err)
	}
	<-p.exited
	if p.err != nil {
		t.Errorf("observe the process: %v", p.err)
	}
	if t.Failed() {
		for _, l := range p.stderrLines() {
			t.Logf("stderr: %s", l.text)
		}
	}
}
