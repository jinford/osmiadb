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
// runs parts parts and waits for them. The call for 0 counts the calls when
// every other goroutine of the bubble waits: the other calls wait in f, and
// the caller waits for the calls.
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
			t.Errorf("the run of the parts = %v, want nil", err)
		}
	})
	if counted.Load() == 0 {
		t.Fatalf("the run of %d parts did not call the part 0", parts)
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

func TestEachOnRunsOnTheGivenNumberOfGoroutines(t *testing.T) {
	for _, tc := range []struct{ workers, parts, want int }{
		{workers: 4, parts: 20, want: 4},
		{workers: 4, parts: 3, want: 3},
		{workers: 1, parts: 20, want: 1},
		{workers: 0, parts: 20, want: 1},
		{workers: -2, parts: 20, want: 1},
	} {
		t.Run(fmt.Sprintf("%d goroutines for %d parts", tc.workers, tc.parts), func(t *testing.T) {
			got := atOnce(t, tc.parts, func(f func(i int) error) error { return EachOn(tc.workers, tc.parts, f) })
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
		err := EachOn(2, len(errOf), func(i int) error {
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
	err := EachOn(1, 10, func(i int) error {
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
	err := EachOn(2, 5, func(i int) error {
		if i == 1 {
			runtime.Goexit()
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "the call for 1 ended its goroutine") {
		t.Errorf("Each = %v, want an error that the call for 1 ended its goroutine", err)
	}
}

func TestStartCallsEachPartOneTime(t *testing.T) {
	for _, n := range []int{0, 1, 7} {
		t.Run(fmt.Sprintf("%d parts", n), func(t *testing.T) {
			calls := make([]atomic.Int32, n)
			err := Start(n, func(i int) error {
				calls[i].Add(1)
				return nil
			}).Wait()
			if err != nil {
				t.Fatalf("Wait = %v, want nil", err)
			}
			for i := range calls {
				if got := calls[i].Load(); got != 1 {
					t.Errorf("Start called the part %d %d times, want 1", i, got)
				}
			}
		})
	}
}

// TestStartRunsEveryCallAtTheSameTime starts more calls than the test has
// CPUs.
func TestStartRunsEveryCallAtTheSameTime(t *testing.T) {
	parts := 2*runtime.GOMAXPROCS(0) + 3
	got := atOnce(t, parts, func(f func(i int) error) error { return Start(parts, f).Wait() })
	if int(got) != parts {
		t.Errorf("%d calls ran at the same time, want all %d", got, parts)
	}
}

func TestStartReturnsWhileTheCallsRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var began, ended atomic.Int32
		calls := Start(3, func(int) error {
			began.Add(1)
			<-release
			ended.Add(1)
			return nil
		})
		// Every call now waits for the test.
		synctest.Wait()
		if b, e := began.Load(), ended.Load(); b != 3 || e != 0 {
			t.Errorf("after Start returned, %d calls began and %d ended, want 3 and 0", b, e)
		}
		close(release)
		if err := calls.Wait(); err != nil {
			t.Errorf("Wait = %v, want nil", err)
		}
		if e := ended.Load(); e != 3 {
			t.Errorf("after Wait returned, %d calls ended, want 3", e)
		}
	})
}

// TestWaitReturnsTheErrorOfTheSmallestPartAfterEveryCallEnded makes a later
// part fail first. The call for 0 waits until every other goroutine of the
// bubble waits or has ended. By then the call for 1 failed, and the caller
// waits in Wait. Only then the call for 0 fails.
func TestWaitReturnsTheErrorOfTheSmallestPartAfterEveryCallEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errOf := []error{errors.New("the part 0 failed"), errors.New("the part 1 failed"), nil}
		var failedLater, ended atomic.Bool
		err := Start(len(errOf), func(i int) error {
			switch i {
			case 0:
				synctest.Wait()
				if !failedLater.Load() {
					t.Errorf("the call for 1 did not fail before the call for 0 went on")
				}
				ended.Store(true)
			case 1:
				failedLater.Store(true)
			}
			return errOf[i]
		}).Wait()
		if !errors.Is(err, errOf[0]) {
			t.Errorf("Wait = %v, want the error of the part 0, which is the smallest part that failed", err)
		}
		if !ended.Load() {
			t.Error("Wait returned before the call for 0 ended")
		}
	})
}
