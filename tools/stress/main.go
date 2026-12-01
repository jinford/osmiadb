// Command stress runs "go test" again and again, until a time budget ends.
//
// The stress run of CI looks for the failures that only some runs of a test
// show. A fixed count of runs takes a time that grows with the tests of the
// package. When that time passes the timeout of "go test", the test binary
// fails with no defect in a test. So stress repeats one run of "go test", a
// pass, while the next pass fits in the budget. A package that grows gets
// fewer passes, and no timeout.
//
// stress starts the first pass at once. It starts each later pass only when
// the time since its own start, with the longest pass so far, is within the
// budget. Each pass gets the time left until the deadline as its -timeout.
// So a test binary that still runs at the deadline ends with a panic that
// names its running tests, before the job of CI ends with no names.
//
// The arguments after "--" go to "go test", which writes its output to the
// standard output and the standard error of stress. After each pass, stress
// writes a line with its number, its result, and its time to the standard
// error. The exit code is 0 when every pass passed, 1 when a pass failed, and
// 2 when stress cannot run "go test".
//
// Usage:
//
//	go run ./tools/stress -budget <duration> -deadline <duration> -- <arguments of go test>
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	exitFailed = 1
	exitError  = 2
)

// goCommand is the command that stress runs as "go".
var goCommand = "go"

func main() {
	os.Exit(run(os.Args[1:], os.Stderr, system{}))
}

// env is what stress uses from outside: the clock and "go test".
type env interface {
	now() time.Time
	// goTest runs go with args. It returns false when the tests failed, and
	// an error when go could not run.
	goTest(args []string) (bool, error)
}

// system is the env of the process.
type system struct{}

func (system) now() time.Time { return time.Now() }

func (system) goTest(args []string) (bool, error) {
	cmd := exec.Command(goCommand, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.Exited() {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("run %s: %w", goCommand, err)
	}
	return true, nil
}

func run(args []string, stderr io.Writer, e env) int {
	budget, deadline, testArgs, err := parse(args)
	if err != nil {
		return fail(stderr, err)
	}
	start := e.now()
	begin := start
	var longest time.Duration
	failed := 0
	for pass := 1; ; pass++ {
		left := (deadline - begin.Sub(start)).Truncate(time.Second)
		// A -timeout of 0 has no limit, so a pass needs at least a second.
		if left < time.Second {
			break
		}
		passed, err := e.goTest(append([]string{"test", "-timeout=" + left.String()}, testArgs...))
		if err != nil {
			return fail(stderr, err)
		}
		end := e.now()
		took := end.Sub(begin)
		longest = max(longest, took)
		result := "passed"
		if !passed {
			result = "failed"
			failed++
		}
		if _, err := fmt.Fprintf(stderr, "stress: pass %d %s in %s\n", pass, result, took.Round(time.Second)); err != nil {
			return fail(stderr, err)
		}
		if end.Sub(start)+longest > budget {
			break
		}
		begin = end
	}
	if failed > 0 {
		return exitFailed
	}
	return 0
}

// parse returns the budget, the deadline, and the arguments of "go test".
func parse(args []string) (budget, deadline time.Duration, testArgs []string, err error) {
	fs := flag.NewFlagSet("stress", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.DurationVar(&budget, "budget", 0, "the time in which stress starts passes")
	fs.DurationVar(&deadline, "deadline", 0, "the time by which every pass ends")
	usage := errors.New("usage: stress -budget <duration> -deadline <duration> -- <arguments of go test>")
	if err := fs.Parse(args); err != nil {
		return 0, 0, nil, fmt.Errorf("%w: %w", usage, err)
	}
	testArgs = fs.Args()
	switch {
	case budget <= 0:
		return 0, 0, nil, fmt.Errorf("%w: the budget is %s, and it must be more than 0", usage, budget)
	case deadline < budget:
		return 0, 0, nil, fmt.Errorf("%w: the deadline %s is before the end of the budget %s", usage, deadline, budget)
	case deadline < time.Second:
		return 0, 0, nil, fmt.Errorf("%w: the deadline is %s, and the timeout of a pass must be at least 1s", usage, deadline)
	case len(testArgs) == 0:
		return 0, 0, nil, fmt.Errorf("%w: no arguments of go test", usage)
	}
	for _, a := range testArgs {
		if name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "="); strings.HasPrefix(a, "-") && (name == "timeout" || name == "test.timeout") {
			return 0, 0, nil, fmt.Errorf("%w: the argument %s of go test sets the timeout, which stress sets for each pass", usage, a)
		}
	}
	return budget, deadline, testArgs, nil
}

func fail(stderr io.Writer, err error) int {
	// The exit code reports the failure even when stderr cannot be written.
	_, _ = fmt.Fprintf(stderr, "stress: %v\n", err)
	return exitError
}
