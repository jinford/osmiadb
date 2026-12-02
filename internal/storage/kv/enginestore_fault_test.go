//go:build osmiatest

package kv_test

// The failure tests of the store on the storage engine. Each fails one
// operation of the disk, the n-th of its class, for each n that the work of
// the test reaches. The tests run in bubbles of testing/synctest: a goroutine
// of the store that stays after the bubble ends fails the test.

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// nth is a vfs.Injector that fails the n-th operation of one class, from 1,
// while it is on. After the failure, it counts each operation that would
// change the disk: a write or a sync.
type nth struct {
	mu    sync.Mutex
	on    bool
	class vfs.Class
	n     int
	seen  int
	// failed is true after the failure, and later the number of the writes
	// and syncs that reached the Fault after it.
	failed bool
	later  []string
}

func (f *nth) inject(class vfs.Class, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed && class != vfs.ClassRead {
		f.later = append(f.later, string(class)+" "+p)
	}
	if !f.on || class != f.class {
		return nil
	}
	f.seen++
	if f.seen == f.n {
		f.failed = true
		return syscall.EIO
	}
	return nil
}

func (f *nth) set(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on = on
}

// state returns the number of the operations of the class that it saw,
// whether one failed, and the writes and syncs after the failure.
func (f *nth) state() (seen int, failed bool, later []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen, f.failed, append([]string(nil), f.later...)
}

// brokenCalls records the calls of OnBroken.
type brokenCalls struct {
	mu   sync.Mutex
	errs []error
	// then, when it is not nil, runs in each call of OnBroken, and its
	// errors are in thens.
	then  func() error
	thens []error
}

func (b *brokenCalls) on(err error) {
	b.mu.Lock()
	b.errs = append(b.errs, err)
	then := b.then
	b.mu.Unlock()
	if then != nil {
		terr := then()
		b.mu.Lock()
		b.thens = append(b.thens, terr)
		b.mu.Unlock()
	}
}

func (b *brokenCalls) all() []error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]error(nil), b.errs...)
}

// thenErrs returns the errors of the calls of then.
func (b *brokenCalls) thenErrs() []error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]error(nil), b.thens...)
}

// faultWork is the work of the failure tests: batches, flushes, merges, a
// delete of a range, a View, and reads of the files. It returns the first
// error of a call of the store.
func faultWork(s *kv.EngineStore) error {
	for round := range 3 {
		for i := range 60 {
			var b kv.Batch
			b.Set(fmt.Appendf(nil, "key %05d", i*3+round), bytes.Repeat([]byte{byte(round)}, 40))
			b.SetApplied(fmt.Appendf(nil, "batch %d %d", round, i))
			if err := s.Write(&b); err != nil {
				return err
			}
		}
		if err := s.Flush(); err != nil {
			return err
		}
	}
	v, err := s.View()
	if err != nil {
		return err
	}
	var b kv.Batch
	b.DeleteRange([]byte("key 00030"), []byte("key 00050"))
	if err := s.Write(&b); err != nil {
		return errors.Join(err, v.Close())
	}
	if err := v.Scan(nil, nil, func([]byte, []byte) error { return nil }); err != nil {
		return errors.Join(err, v.Close())
	}
	if err := v.Close(); err != nil {
		return err
	}
	if err := s.Flush(); err != nil {
		return err
	}
	waitVirtual(time.Minute)
	synctest.Wait()
	for i := range 60 {
		if _, _, err := s.Get(fmt.Appendf(nil, "key %05d", i*5)); err != nil {
			return err
		}
	}
	return s.Scan(nil, nil, func([]byte, []byte) error { return nil })
}

// waitVirtual waits for d of the virtual time of the bubble of the caller.
func waitVirtual(d time.Duration) {
	t := clock.NewTimer(clock.Real{}, d)
	<-t.C()
}

// faultRun is the result of one run of the work with the n-th operation of
// a class failing.
type faultRun struct {
	seen   int
	failed bool
}

// runFault runs the work on a store whose n-th operation of the class fails,
// in a bubble, and checks the store after the failure: OnBroken ran once,
// with no lock held, since it closes the store; every call returns the first
// error, Close too; no write or sync reached the disk after the failure; and
// the owner goroutine ended. It returns the error of a failed check.
func runFault(t *testing.T, class vfs.Class, n int) (run faultRun, failure error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		failure = checkFault(class, n, &run)
	})
	return run, failure
}

// checkFault is the body of runFault in its bubble.
func checkFault(class vfs.Class, n int, run *faultRun) error {
	inj := &nth{class: class, n: n}
	fsys := vfs.NewFault(vfs.NewMem(), inj.inject)
	f := ownerFixed()
	calls := &brokenCalls{}
	var s *kv.EngineStore
	calls.then = func() error { return s.Close() }
	inj.set(true)
	var err error
	s, err = kv.OpenWith(fsys, "kv", kv.Options{OnBroken: calls.on, Clock: clock.Real{}, Group: keyspace.Group}, &f, false)
	if err != nil {
		run.seen, run.failed, _ = inj.state()
		if !run.failed {
			return fmt.Errorf("the open failed with no failure of the disk: %w", err)
		}
		return nil
	}
	workErr := faultWork(s)
	synctest.Wait()
	seen, failed, later := inj.state()
	run.seen, run.failed = seen, failed
	if !failed {
		if workErr != nil {
			return fmt.Errorf("the work failed with no failure of the disk: %w", workErr)
		}
		return s.Close()
	}
	defer func() { _ = s.Close() }()
	errs := calls.all()
	if len(errs) != 1 {
		return fmt.Errorf("after the failure, OnBroken ran %d times, want once; the work returned %w", len(errs), workErr)
	}
	first := errs[0]
	mark := diskerr.ErrWriteFailed
	if class == vfs.ClassRead {
		mark = diskerr.ErrDataCorrupted
	}
	if !errors.Is(first, mark) || !errors.Is(first, syscall.EIO) {
		return fmt.Errorf("OnBroken got %w, want the failure with the mark %w", first, mark)
	}
	if workErr != nil && !errors.Is(workErr, first) && !errors.Is(workErr, kv.ErrClosed) {
		return fmt.Errorf("the work returned %w, want the first error %w", workErr, first)
	}
	if closes := calls.thenErrs(); len(closes) != 1 || !errors.Is(closes[0], first) {
		return fmt.Errorf("the Close that OnBroken made returned %w, want the first error %w", errors.Join(closes...), first)
	}
	var b kv.Batch
	b.Set([]byte("after"), nil)
	if err := s.Write(&b); !errors.Is(err, kv.ErrClosed) {
		return fmt.Errorf("a Write after the Close returned %w, want %w", err, kv.ErrClosed)
	}
	if len(later) > 0 {
		return fmt.Errorf("after the failure, %d writes and syncs reached the disk: %s", len(later), strings.Join(later, ", "))
	}
	if !s.OwnerEnded() {
		return errors.New("the owner goroutine did not end after the break")
	}
	return nil
}

// TestAFailureAtEachPlaceBreaksTheStore fails the n-th write, sync, and read
// of the disk, for each n that the work reaches. The store breaks: OnBroken
// runs once, from the owner goroutine with no lock held, and may close the
// store; the calls return the first error; no later write or sync reaches the
// disk (SE-10); and no goroutine of the store remains.
func TestAFailureAtEachPlaceBreaksTheStore(t *testing.T) {
	for _, class := range []vfs.Class{vfs.ClassWrite, vfs.ClassSync, vfs.ClassRead} {
		t.Run(string(class), func(t *testing.T) {
			broke := 0
			n := 1
			for ; ; n++ {
				run, err := runFault(t, class, n)
				if err != nil {
					t.Fatalf("the failure of the operation %d of the class %s: %v", n, class, err)
				}
				if !run.failed {
					break
				}
				broke++
			}
			if broke < 10 {
				t.Fatalf("the work broke the store at %d places of the class %s, want 10 or more", broke, class)
			}
			t.Logf("the work broke the store at %d places of the class %s", broke, class)
		})
	}
}

// TestAFailedReadOnAnIdleStoreReachesTheOwner breaks the store with a read
// of a View, with no Write after it. The owner goroutine hears of the break
// from the goroutine of the read, and calls OnBroken (EL-3).
func TestAFailedReadOnAnIdleStoreReachesTheOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inj := &nth{class: vfs.ClassRead, n: 1}
		fsys := vfs.NewFault(vfs.NewMem(), inj.inject)
		calls := &brokenCalls{}
		f := ownerFixed()
		first := openOwned(t, fsys, f, nil)
		writeKeys(t, first, 0, 50)
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		s := openOwnedBroken(t, fsys, f, calls.on)
		v := view(t, s)
		synctest.Wait()
		inj.set(true)
		_, _, err := v.Get([]byte("key 00003"))
		if !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Fatalf("the Get with a failed read returned %v, want corrupted data", err)
		}
		synctest.Wait()
		if errs := calls.all(); len(errs) != 1 || !errors.Is(errs[0], err) {
			t.Fatalf("after the failed read, OnBroken got %v, want the error of the read once", errs)
		}
		if !s.OwnerEnded() {
			t.Fatal("the owner goroutine did not end after the break")
		}
		if err := s.Close(); !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Fatalf("Close returned %v, want the first error", err)
		}
	})
}

// openOwnedBroken opens the store as openOwned does, with the function
// OnBroken, and closes it at the end of the test, when the test did not
// close it: a test that breaks the store expects any error of that Close.
func openOwnedBroken(t *testing.T, fsys vfs.FS, f base.Fixed, onBroken func(error)) *kv.EngineStore {
	t.Helper()
	s, err := kv.OpenWith(fsys, "kv", kv.Options{OnBroken: onBroken, Clock: clock.Real{}, Group: keyspace.Group}, &f, false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestAWaitingWriteAndFlushReturnTheFirstError makes a Write and a Flush
// wait for a flush that has no room, and breaks the store with a failed read.
// Both return the first error.
func TestAWaitingWriteAndFlushReturnTheFirstError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inj := &nth{class: vfs.ClassRead, n: 1}
		space := &spaceFS{FS: vfs.NewMem(), avail: 1 << 40}
		f := ownerFixed()
		f.MemtableSize = 16 << 10
		calls := &brokenCalls{}
		fsys := vfs.NewFault(space, inj.inject)
		first := openOwned(t, fsys, f, nil)
		writeKeys(t, first, 0, 20)
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		s := openOwnedBroken(t, fsys, f, calls.on)
		space.set(0)
		i := 1000
		for stats(t, s).WriteBufferBytes < 2*f.MemtableSize {
			writeKeys(t, s, i, 1)
			i++
		}
		wrote, flushed := make(chan error, 1), make(chan error, 1)
		go func() {
			var b kv.Batch
			b.Set([]byte("waits"), nil)
			wrote <- s.Write(&b)
		}()
		go func() { flushed <- s.Flush() }()
		synctest.Wait()
		inj.set(true)
		_, _, err := s.Get([]byte("key 00003"))
		if !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Fatalf("the Get with a failed read returned %v, want corrupted data", err)
		}
		if werr := <-wrote; !errors.Is(werr, err) {
			t.Errorf("the waiting Write returned %v, want the first error %v", werr, err)
		}
		if ferr := <-flushed; !errors.Is(ferr, err) {
			t.Errorf("the waiting Flush returned %v, want the first error %v", ferr, err)
		}
		if cerr := s.Close(); !errors.Is(cerr, err) {
			t.Errorf("Close returned %v, want the first error", cerr)
		}
		synctest.Wait()
		if errs := calls.all(); len(errs) != 1 {
			t.Errorf("OnBroken ran %d times, want once", len(errs))
		}
	})
}

// TestTheFailureTestFindsAnOwnerThatDoesNotReport turns on the deliberate
// defect that makes the owner goroutine end after a break without OnBroken.
// The check of the failure test reports it.
func TestTheFailureTestFindsAnOwnerThatDoesNotReport(t *testing.T) {
	kv.SetSkipReport(true)
	t.Cleanup(func() { kv.SetSkipReport(false) })
	run, err := runFault(t, vfs.ClassSync, 10)
	if !run.failed || err == nil || !strings.Contains(err.Error(), "OnBroken ran 0 times") {
		t.Fatalf("the failure test with the defect returned %v, want the report of no call of OnBroken", err)
	}
}
