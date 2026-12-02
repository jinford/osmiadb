// Package leakcheck runs the tests of a test binary, and fails them when a
// goroutine remains after the last test. A goroutine that lives longer than
// its test can change the result of a later test in the same process.
//
// Each test package runs its tests through Run:
//
//	func TestMain(m *testing.M) { os.Exit(leakcheck.Run(m)) }
//
// tools/testcheck reports a test package that has no TestMain, and a call of
// testing.M.Run outside this package.
package leakcheck

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// fuzzing allows the goroutine that the fuzzing engine of the testing
// package leaves. With -test.fuzz, the engine calls signal.NotifyContext for
// an interrupt, and the goroutine of os/signal then remains. It applies to
// every binary, and only with -test.fuzz.
var fuzzing = entry{
	creator: "os/signal.Notify",
	reason:  "with -test.fuzz, the fuzzing engine of the testing package waits for an interrupt through os/signal, and that goroutine remains",
}

// entry is a goroutine that may remain after the tests.
type entry struct {
	// creator is the import path of a package, or the name of a function as
	// a stack shows it. The entry allows a goroutine that a function of the
	// package or of a package under it created, or that the function or a
	// function literal in it created.
	creator string
	// reason says why the goroutine may remain.
	reason string
}

// wait is the longest time that Run waits for the goroutines of the tests to
// end, and poll is the time between two looks at them. A goroutine can end a
// short time after the test that ended it returns, such as a goroutine that
// waits for the network.
const (
	wait = 5 * time.Second
	poll = 10 * time.Millisecond
)

// Run runs the tests of m, and returns the exit code of the test binary.
// When the tests pass and a goroutine that no entry allows remains, Run
// writes the stack of each such goroutine to stderr, and returns 1.
func Run(m *testing.M) int {
	code := m.Run()
	if code != 0 {
		return code
	}
	f := flag.Lookup("test.fuzz")
	return check(os.Stderr, stacks, entries(f != nil && f.Value.String() != ""), wait)
}

// entries returns the entries that allow a goroutine to remain: the entry
// of fuzzing with -test.fuzz, and none without it.
func entries(fuzz bool) []entry {
	if fuzz {
		return []entry{fuzzing}
	}
	return nil
}

// check waits until no goroutine that the entries do not allow remains, for
// at most the time wait. It returns 0 when none remains. Otherwise it writes
// the stacks of the remaining goroutines to w, and returns 1. stacks returns
// the stack of each goroutine to check.
func check(w io.Writer, stacks func() []string, entries []entry, wait time.Duration) int {
	var left []string
	for start := time.Now(); ; time.Sleep(poll) {
		left = slices.DeleteFunc(stacks(), func(s string) bool { return isAllowed(s, entries) })
		if len(left) == 0 {
			return 0
		}
		if time.Since(start) >= wait {
			break
		}
	}
	if _, err := fmt.Fprintf(w, "leakcheck: %d goroutines remain after the tests:\n\n%s\n", len(left), strings.Join(left, "\n\n")); err != nil {
		return 2
	}
	return 1
}

// stacks returns the stack of each goroutine other than the goroutine that
// calls it. The runtime leaves out its own goroutines.
func stacks() []string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	// The first stack is the stack of the goroutine that calls Stack.
	all := bytes.Split(bytes.TrimSpace(buf), []byte("\n\n"))
	out := make([]string, 0, len(all)-1)
	for _, s := range all[1:] {
		out = append(out, string(s))
	}
	return out
}

// isAllowed reports whether one of the entries allows the goroutine with the
// stack s.
func isAllowed(s string, entries []entry) bool {
	fn := creator(s)
	return fn != "" && slices.ContainsFunc(entries, func(a entry) bool {
		rest, ok := strings.CutPrefix(fn, a.creator)
		return ok && (rest == "" || strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "/"))
	})
}

// creator returns the function that created the goroutine with the stack s,
// or "" when the stack does not name it.
func creator(s string) string {
	for line := range strings.Lines(s) {
		if rest, ok := strings.CutPrefix(line, "created by "); ok {
			fn, _, _ := strings.Cut(strings.TrimSpace(rest), " in goroutine ")
			return fn
		}
	}
	return ""
}
