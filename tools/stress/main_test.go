package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// pass is a pass that the fake go test runs: its time on the fake clock, and
// its result.
type pass struct {
	took   time.Duration
	passed bool
	err    error
}

// fake is an env whose clock moves when its go test runs a pass, and by tick
// after each read. So the test decides the time of each pass, and the order
// of the passes and of the reads of the clock is that of the calls.
type fake struct {
	clock  time.Time
	tick   time.Duration
	passes []pass
	calls  [][]string
}

func (f *fake) now() time.Time {
	t := f.clock
	f.clock = f.clock.Add(f.tick)
	return t
}

func (f *fake) goTest(args []string) (bool, error) {
	f.calls = append(f.calls, args)
	if len(f.calls) > len(f.passes) {
		return false, errors.New("the test planned no such pass")
	}
	p := f.passes[len(f.calls)-1]
	f.clock = f.clock.Add(p.took)
	return p.passed, p.err
}

// timeouts returns the -timeout argument of each call of go test.
func (f *fake) timeouts() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, c[1])
	}
	return out
}

func runStress(e env, args ...string) (code int, stderr string) {
	var out bytes.Buffer
	code = run(args, &out, e)
	return code, out.String()
}

func TestPassesStartWhileTheLongestPassFitsInTheBudget(t *testing.T) {
	// The first pass is the longest. After the fourth pass, 7 minutes have
	// passed, and the longest pass does not fit in the 3 minutes left. The
	// last pass alone would fit.
	f := &fake{passes: []pass{
		{took: 4 * time.Minute, passed: true},
		{took: time.Minute, passed: true},
		{took: time.Minute, passed: true},
		{took: time.Minute, passed: true},
	}}
	code, stderr := runStress(f, "-budget", "10m", "-deadline", "15m", "--", "-race", "-count=5", "./internal/...")
	if code != 0 {
		t.Fatalf("code %d, stderr %q; want 0", code, stderr)
	}
	want := [][]string{
		{"test", "-timeout=15m0s", "-race", "-count=5", "./internal/..."},
		{"test", "-timeout=11m0s", "-race", "-count=5", "./internal/..."},
		{"test", "-timeout=10m0s", "-race", "-count=5", "./internal/..."},
		{"test", "-timeout=9m0s", "-race", "-count=5", "./internal/..."},
	}
	if !slices.EqualFunc(f.calls, want, slices.Equal) {
		t.Errorf("calls of go\n%q\nwant\n%q", f.calls, want)
	}
	wantErr := "stress: pass 1 passed in 4m0s\nstress: pass 2 passed in 1m0s\nstress: pass 3 passed in 1m0s\nstress: pass 4 passed in 1m0s\n"
	if stderr != wantErr {
		t.Errorf("stderr\n%s\nwant\n%s", stderr, wantErr)
	}
}

// A pass of a package that grew can take longer than the default timeout of
// go test, which is 10 minutes. The pass still gets the time left until the
// deadline, and it is the only pass when it is longer than the budget.
func TestAPassLongerThanTheBudgetRunsOnceWithTheDeadlineAsItsTimeout(t *testing.T) {
	f := &fake{passes: []pass{{took: 20 * time.Minute, passed: true}}}
	code, stderr := runStress(f, "-budget=12m", "-deadline=22m", "--", "./test/harness")
	if code != 0 {
		t.Fatalf("code %d, stderr %q; want 0", code, stderr)
	}
	if got, want := f.timeouts(), []string{"-timeout=22m0s"}; !slices.Equal(got, want) {
		t.Errorf("timeouts %q, want %q", got, want)
	}
}

// The clock moves between two reads. The first pass still gets the whole
// deadline, so a deadline of 1s gives one pass, not none.
func TestTheFirstPassGetsTheWholeDeadline(t *testing.T) {
	f := &fake{tick: time.Millisecond, passes: []pass{{took: time.Second, passed: true}}}
	code, stderr := runStress(f, "-budget=1s", "-deadline=1s", "--", "./tools/...")
	if code != 0 {
		t.Fatalf("code %d, stderr %q; want 0", code, stderr)
	}
	if got, want := f.timeouts(), []string{"-timeout=1s"}; !slices.Equal(got, want) {
		t.Errorf("timeouts %q, want %q", got, want)
	}
}

func TestAFailedPassFailsStressAfterTheLaterPasses(t *testing.T) {
	f := &fake{passes: []pass{
		{took: time.Minute, passed: false},
		{took: time.Minute, passed: true},
	}}
	code, stderr := runStress(f, "-budget=2m", "-deadline=4m", "--", "./test/conformance")
	if code != exitFailed {
		t.Errorf("code %d, want %d", code, exitFailed)
	}
	if len(f.calls) != 2 {
		t.Errorf("%d passes, want 2", len(f.calls))
	}
	want := "stress: pass 1 failed in 1m0s\nstress: pass 2 passed in 1m0s\n"
	if stderr != want {
		t.Errorf("stderr\n%s\nwant\n%s", stderr, want)
	}
}

// A -timeout of 0 would give the pass no limit. So no pass starts with less
// than a second left until the deadline, even when the passes fit in the
// budget.
func TestNoPassStartsWithLessThanASecondLeft(t *testing.T) {
	f := &fake{passes: []pass{
		{took: 300 * time.Millisecond, passed: true},
		{took: 300 * time.Millisecond, passed: true},
	}}
	code, stderr := runStress(f, "-budget=1s", "-deadline=1s", "--", "./tools/...")
	if code != 0 {
		t.Fatalf("code %d, stderr %q; want 0", code, stderr)
	}
	if got, want := f.timeouts(), []string{"-timeout=1s"}; !slices.Equal(got, want) {
		t.Errorf("timeouts %q, want %q", got, want)
	}
}

func TestGoThatCannotRunStopsStress(t *testing.T) {
	f := &fake{passes: []pass{{took: time.Second, err: errors.New("run go: exec: \"go\": executable file not found in $PATH")}}}
	code, stderr := runStress(f, "-budget=1m", "-deadline=2m", "--", "./tools/...")
	if code != exitError {
		t.Errorf("code %d, want %d", code, exitError)
	}
	if len(f.calls) != 1 {
		t.Errorf("%d passes, want 1", len(f.calls))
	}
	if want := "stress: run go: exec: \"go\": executable file not found in $PATH\n"; stderr != want {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
}

func TestUsage(t *testing.T) {
	const usage = "stress: usage: stress -budget <duration> -deadline <duration> -- <arguments of go test>: "
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no budget", []string{"-deadline=1m", "--", "./..."}, "the budget is 0s, and it must be more than 0"},
		{"deadline before the budget", []string{"-budget=2m", "-deadline=1m", "--", "./..."}, "the deadline 1m0s is before the end of the budget 2m0s"},
		{"deadline under a second", []string{"-budget=500ms", "-deadline=900ms", "--", "./..."}, "the deadline is 900ms, and the timeout of a pass must be at least 1s"},
		{"no arguments of go test", []string{"-budget=1m", "-deadline=1m"}, "no arguments of go test"},
		{"a flag of go test before --", []string{"-budget=1m", "-deadline=1m", "-race", "./..."}, "flag provided but not defined: -race"},
		{"a timeout", []string{"-budget=1m", "-deadline=1m", "--", "-timeout", "5m", "./..."}, "the argument -timeout of go test sets the timeout, which stress sets for each pass"},
		{"a timeout with a value", []string{"-budget=1m", "-deadline=1m", "--", "--timeout=5m", "./..."}, "the argument --timeout=5m of go test sets the timeout, which stress sets for each pass"},
		{"a timeout of the test binary", []string{"-budget=1m", "-deadline=1m", "--", "-test.timeout=5m", "./..."}, "the argument -test.timeout=5m of go test sets the timeout, which stress sets for each pass"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{}
			code, stderr := runStress(f, tc.args...)
			if code != exitError {
				t.Errorf("code %d, want %d", code, exitError)
			}
			if want := usage + tc.want + "\n"; stderr != want {
				t.Errorf("stderr\n%q\nwant\n%q", stderr, want)
			}
			if len(f.calls) != 0 {
				t.Errorf("go ran %d times, want 0", len(f.calls))
			}
		})
	}
}

// TestSystemGoTest runs the test binary as the go command, with the exit that
// fakeGoEnv gives.
func TestSystemGoTest(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := goCommand
	t.Cleanup(func() { goCommand = old })
	for _, tc := range []struct {
		name    string
		command string
		exit    string
		passed  bool
		err     string
	}{
		{name: "the tests passed", command: exe, exit: "0", passed: true},
		{name: "the tests failed", command: exe, exit: "1", passed: false},
		{name: "go ended on a signal", command: exe, exit: "kill", err: "run " + exe + ": signal: killed"},
		{name: "go does not exist", command: filepath.Join(t.TempDir(), "go"), exit: "0", err: "no such file or directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goCommand = tc.command
			t.Setenv(fakeGoEnv, tc.exit)
			passed, err := system{}.goTest([]string{"test", "./..."})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error %v, want one with %q", err, tc.err)
				}
				return
			}
			if err != nil || passed != tc.passed {
				t.Errorf("passed %t, error %v; want %t and no error", passed, err, tc.passed)
			}
		})
	}
}
