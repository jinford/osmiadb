// Package testworkers runs the independent parts of a test on several
// goroutines.
//
// A test with many parts that do not depend on each other, such as a crash
// at each point of a recording, is slow when it runs them one after the
// other. A test that starts goroutines for them by hand goes wrong in two
// ways. It reports the failure that happens to come first, so the result
// differs from run to run. Or it fails the test from a goroutine that is not
// the goroutine of the test, which ends only that goroutine. The tests run
// such parts only through this package.
package testworkers

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
)

// Each calls f(i) for each i from 0 to n-1, on as many goroutines as
// GOMAXPROCS at the same time. It returns after every call that it started
// has ended, so no goroutine of Each runs after it.
//
// When a call fails, Each starts no more calls, and returns the error of the
// smallest i whose call failed. Each gives out the values of i in their
// order, and calls f for every value that it gave out. So, when each f(i)
// passes or fails the same from run to run, Each returns the error that a
// loop from 0 to n-1 on one goroutine meets first.
//
// f runs on other goroutines than the caller, and several calls run at the
// same time. A call must return its failure. It must not call FailNow,
// Fatal, or Skip of the test, which end only the goroutine that calls them:
// such a call fails with an error of Each. A call that panics fails too.
// When it is the call with the smallest i, Each panics on the goroutine of
// the caller, with the value of the panic and the stack of the call.
func Each(n int, f func(i int) error) error {
	return each(runtime.GOMAXPROCS(0), n, f)
}

// each is Each on the given number of goroutines.
func each(workers, n int, f func(i int) error) error {
	var (
		next   atomic.Int64 // the next i to start
		failed atomic.Bool  // a call failed, so no more calls start

		mu sync.Mutex
		// first is the failure with the smallest i. Its i is n while no
		// call failed.
		first = failure{i: n}
	)
	fail := func(fl failure) {
		failed.Store(true)
		mu.Lock()
		defer mu.Unlock()
		if fl.i < first.i {
			first = fl
		}
	}
	// call calls f(i), and records its failure. The deferred function runs
	// also when f(i) panics, and when f(i) ends the goroutine.
	call := func(i int) {
		returned := false
		defer func() {
			if returned {
				return
			}
			if v := recover(); v != nil {
				fail(failure{i: i, panicked: true, value: v, stack: debug.Stack()})
				return
			}
			fail(failure{i: i, err: fmt.Errorf("the call for %d ended its goroutine; it must return its failure, and not call FailNow, Fatal, or Skip", i)})
		}()
		if err := f(i); err != nil {
			fail(failure{i: i, err: err})
		}
		returned = true
	}
	var wg sync.WaitGroup
	for range min(n, workers) {
		wg.Go(func() {
			for !failed.Load() {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				call(i)
			}
		})
	}
	wg.Wait()
	if first.panicked {
		panic(fmt.Sprintf("%v\n\nthe stack of the call for %d, which panicked:\n%s", first.value, first.i, first.stack))
	}
	return first.err
}

// failure is the failure of the call for i: an error, or a panic with its
// value and the stack of the call.
type failure struct {
	i        int
	err      error
	panicked bool
	value    any
	stack    []byte
}
