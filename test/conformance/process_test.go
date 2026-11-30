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
// its exit code and the lines that it writes to stdout and stderr.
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
	stdout []outputLine
	stderr []outputLine
}

// outputLine is one line that a process wrote to stdout or stderr.
type outputLine struct {
	// text is the line as the process wrote it, without the line break.
	text string
	// fields is the line decoded as a JSON object. It is nil when the line is
	// not a JSON object, such as a line of plain text or a JSON object with a
	// duplicate member name.
	fields map[string]any
}

// startOsmia starts the osmia binary. See startProgram. The output check
// checks the output of the process when the test ends.
func startOsmia(t *testing.T, args, env []string) *process {
	t.Helper()
	p := startProgram(t, osmiaPath(t), args, env)
	outputCheck.watch(p)
	return p
}

// startOsmiaTest starts the test-only osmia binary. See startOsmia.
func startOsmiaTest(t *testing.T, args, env []string) *process {
	t.Helper()
	p := startProgram(t, osmiaTestPath(t), args, env)
	outputCheck.watch(p)
	return p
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
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("connect to the stdout of %s: %v", path, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("connect to the stderr of %s: %v", path, err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", path, err)
	}
	p.proc = cmd.Process
	go p.collect(cmd, stdout, stderr)
	t.Cleanup(func() {
		p.stop(t)
		outputCheck.checkProcess(t, p)
	})
	return p
}

// collect reads stdout and stderr line by line until the process closes
// them, and then waits for the process to exit.
func (p *process) collect(cmd *exec.Cmd, stdout, stderr io.Reader) {
	errs := make(chan error, 2)
	go func() { errs <- p.read(stdout, &p.stdout, "stdout") }()
	go func() { errs <- p.read(stderr, &p.stderr, "stderr") }()
	readErr := errors.Join(<-errs, <-errs)
	waitErr := cmd.Wait()
	if _, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		waitErr = nil
	}
	p.state = cmd.ProcessState
	p.err = errors.Join(readErr, waitErr)
	close(p.exited)
}

// read reads r line by line until it ends, and adds each line to lines.
func (p *process) read(r io.Reader, lines *[]outputLine, name string) error {
	br := bufio.NewReader(r)
	for {
		b, err := br.ReadBytes('\n')
		if len(b) > 0 {
			p.addLine(lines, bytes.TrimSuffix(b, []byte("\n")))
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
	}
}

func (p *process) addLine(lines *[]outputLine, b []byte) {
	l := outputLine{text: string(b)}
	if err := json.Unmarshal(b, &l.fields); err != nil {
		l.fields = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	*lines = append(*lines, l)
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

// stdoutLines returns the lines that the process has written to stdout so far.
// After wait returns, they are all the lines.
func (p *process) stdoutLines() []outputLine {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.stdout)
}

// stderrLines returns the lines that the process has written to stderr so far.
// After wait returns, they are all the lines.
func (p *process) stderrLines() []outputLine {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.stderr)
}

// logLines returns the log lines that osmia has written so far. It is the
// only function that knows to which stream osmia writes its log.
func (p *process) logLines() []outputLine {
	return p.stdoutLines()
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
		for _, l := range p.stdoutLines() {
			t.Logf("stdout: %s", l.text)
		}
		for _, l := range p.stderrLines() {
			t.Logf("stderr: %s", l.text)
		}
	}
}
