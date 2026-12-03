//go:build linux

package conformance

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// openTerminal opens a new pseudo-terminal, and returns its two ends. A
// process that has the terminal end reads what the test writes to the
// control end, and the test reads from the control end what the process
// writes. The test closes both ends when it ends.
func openTerminal(t *testing.T) (control, terminal *os.File) {
	t.Helper()
	control, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() }) // a second close of an end that the test closed fails
	fd := int(control.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlock the pseudo-terminal: %v", err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("get the number of the pseudo-terminal: %v", err)
	}
	terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open the terminal end of the pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = terminal.Close() }) // a second close of an end that the test closed fails
	return control, terminal
}

// endOfInput is the character that ends the input of a terminal: Ctrl-D at
// the start of a line.
const endOfInput = "\x04"

// runOnTerminal runs osmia with args, with a terminal as its standard input.
// The test types input on the terminal before osmia starts. When
// stdoutTerminal is true, the standard output of osmia is the terminal too,
// and the stdout of the result is all that the terminal shows, with the
// echo of input. Otherwise it is the standard output of osmia alone.
func runOnTerminal(t *testing.T, args []string, input string, stdoutTerminal bool) cliRun {
	t.Helper()
	control, terminal := openTerminal(t)
	if _, err := io.WriteString(control, input); err != nil {
		t.Fatalf("type on the terminal: %v", err)
	}
	cmd := exec.Command(osmiaPath(t), args...)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{}
	cmd.Stdin = terminal
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if stdoutTerminal {
		cmd.Stdout = terminal
	}
	err := cmd.Run()
	code := 0
	if err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatalf("run osmia %q: %v", args, err)
		}
		code = exit.ExitCode()
	}
	out := stdout.String()
	if stdoutTerminal {
		if err := terminal.Close(); err != nil {
			t.Fatalf("close the terminal end: %v", err)
		}
		// With no terminal end open, a read past the output fails with EIO.
		shown, err := io.ReadAll(control)
		if err != nil && !errors.Is(err, syscall.EIO) {
			t.Fatalf("read the terminal: %v", err)
		}
		out = strings.ReplaceAll(string(shown), "\r\n", "\n")
	}
	return cliRun{code: code, stdout: out, stderr: stderr.String()}
}

// On a terminal, osmia sql runs each statement when its ';' arrives. A failed
// statement writes its error to the standard error and does not end the run.
// The end of the input ends the run with 0.
func TestSQLInteractiveGoesOnAfterAFailure(t *testing.T) {
	parallel(t)
	s := startServer(t)
	sqlCLI(t, s, "", "-c", cliSetUp).wantExit(t, 0)
	input := "SELECT nope FROM accounts;\nSELECT id, owner\n  FROM accounts ORDER BY id;\n" + endOfInput
	r := runOnTerminal(t, []string{"sql", "--addr", s.addr}, input, false)
	r.wantExit(t, 0)
	if got, want := ownerRecords(t, r), []any{"a;b", "c"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the owners are %v, want %v\nstdout:\n%s\nstderr:\n%s", got, want, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "osmia sql:") {
		t.Errorf("the standard error has no error of the failed statement:\n%s", r.stderr)
	}
}

// When the standard output is a terminal, the default format is table.
func TestSQLWritesATableToATerminal(t *testing.T) {
	parallel(t)
	s := startServer(t)
	sqlCLI(t, s, "", "-c", cliSetUp).wantExit(t, 0)
	r := runOnTerminal(t, []string{"sql", "--addr", s.addr, "-c", cliSelectRows}, "", true)
	r.wantExit(t, 0)
	if !strings.Contains(r.stdout, "owner") || strings.Contains(r.stdout, `{"`) {
		t.Errorf("the terminal shows no table, or shows JSON:\n%s", r.stdout)
	}
}
