package testworkers

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestEachCallsEachPartOneTime(t *testing.T) {
	for _, n := range []int{0, 1, 2, 1000} {
		t.Run(fmt.Sprintf("%d parts", n), func(t *testing.T) {
			calls := make([]atomic.Int32, n)
			err := Each(n, func(i int) error {
				calls[i].Add(1)
				return nil
			})
			if err != nil {
				t.Fatalf("Each = %v, want nil", err)
			}
			for i := range calls {
				if got := calls[i].Load(); got != 1 {
					t.Errorf("Each called the part %d %d times, want 1", i, got)
				}
			}
		})
	}
}

// atOnce returns how many calls of f run at the same time under run, which
// is Each or each with parts parts. The call for 0 counts the calls when
// every other goroutine of the bubble waits: the other calls wait in f, and
// the caller waits for Each.
func atOnce(t *testing.T, parts int, run func(f func(i int) error) error) int32 {
	t.Helper()
	var running, counted atomic.Int32
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		err := run(func(i int) error {
			running.Add(1)
			defer running.Add(-1)
			if i == 0 {
				synctest.Wait()
				counted.Store(running.Load())
				close(release)
			}
			<-release
			return nil
		})
		if err != nil {
			t.Errorf("Each = %v, want nil", err)
		}
	})
	if counted.Load() == 0 {
		t.Fatalf("Each of %d parts did not call the part 0", parts)
	}
	return counted.Load()
}

func TestEachRunsAsManyCallsAsGOMAXPROCSAtTheSameTime(t *testing.T) {
	want := int32(runtime.GOMAXPROCS(0))
	got := atOnce(t, 1000, func(f func(i int) error) error { return Each(1000, f) })
	if got != want {
		t.Errorf("%d calls ran at the same time, want %d, which is GOMAXPROCS", got, want)
	}
}

func TestEachRunsNoMoreGoroutinesThanParts(t *testing.T) {
	for _, tc := range []struct{ workers, parts, want int }{
		{workers: 4, parts: 20, want: 4},
		{workers: 4, parts: 3, want: 3},
		{workers: 1, parts: 20, want: 1},
	} {
		t.Run(fmt.Sprintf("%d goroutines for %d parts", tc.workers, tc.parts), func(t *testing.T) {
			got := atOnce(t, tc.parts, func(f func(i int) error) error { return each(tc.workers, tc.parts, f) })
			if int(got) != tc.want {
				t.Errorf("%d calls ran at the same time, want %d", got, tc.want)
			}
		})
	}
}

// TestEachReturnsTheErrorOfTheSmallestPartAfterEveryCallEnded makes a later
// part fail first. The call for 3 waits until every other goroutine of the
// bubble waits or has ended. By then the call for 4 failed, its goroutine
// ended, and the caller waits for Each. Only then the call for 3 fails.
func TestEachReturnsTheErrorOfTheSmallestPartAfterEveryCallEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errOf := []error{3: errors.New("the part 3 failed"), 4: errors.New("the part 4 failed"), 9: nil}
		var failedLater, ended atomic.Bool
		var called sync.Map
		err := each(2, len(errOf), func(i int) error {
			called.Store(i, true)
			switch i {
			case 3:
				synctest.Wait()
				if !failedLater.Load() {
					t.Errorf("the call for 4 did not fail before the call for 3 went on")
				}
				ended.Store(true)
			case 4:
				failedLater.Store(true)
			}
			return errOf[i]
		})
		if !errors.Is(err, errOf[3]) {
			t.Errorf("Each = %v, want the error of the part 3, which is the smallest part that failed", err)
		}
		if !ended.Load() {
			t.Error("Each returned before the call for 3 ended")
		}
		for i := 5; i < len(errOf); i++ {
			if _, ok := called.Load(i); ok {
				t.Errorf("Each called the part %d after the part 4 failed and the part 3 waited", i)
			}
		}
	})
}

func TestEachStartsNoCallAfterAFailure(t *testing.T) {
	errFailed := errors.New("the part 2 failed")
	var called []int
	err := each(1, 10, func(i int) error {
		called = append(called, i)
		if i == 2 {
			return errFailed
		}
		return nil
	})
	if !errors.Is(err, errFailed) {
		t.Errorf("Each = %v, want the error of the part 2", err)
	}
	if want := []int{0, 1, 2}; fmt.Sprint(called) != fmt.Sprint(want) {
		t.Errorf("Each on one goroutine called the parts %v, want %v", called, want)
	}
}

func TestEachPanicsOnTheCallerWhenACallPanics(t *testing.T) {
	var value any
	func() {
		defer func() { value = recover() }()
		err := Each(5, func(i int) error {
			if i == 2 {
				panicInPart()
			}
			return nil
		})
		t.Errorf("Each returned %v, want a panic", err)
	}()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("Each panicked with %v, want a text", value)
	}
	for _, want := range []string{"the part panics on purpose", "the stack of the call for 2", "panicInPart"} {
		if !strings.Contains(text, want) {
			t.Errorf("the panic of Each does not contain %q:\n%s", want, text)
		}
	}
}

// panicInPart panics. Its name is in the stack that Each gives.
func panicInPart() {
	panic("the part panics on purpose")
}

// TestEachFailsACallThatEndsItsGoroutine ends the goroutine of a call as
// FailNow of a test does.
func TestEachFailsACallThatEndsItsGoroutine(t *testing.T) {
	err := each(2, 5, func(i int) error {
		if i == 1 {
			runtime.Goexit()
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "the call for 1 ended its goroutine") {
		t.Errorf("Each = %v, want an error that the call for 1 ended its goroutine", err)
	}
}
