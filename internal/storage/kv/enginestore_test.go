package kv_test

// The tests of the owner goroutine of the store on the storage engine. They
// run in bubbles of testing/synctest, on the clock of the operating system,
// which is the virtual time of the bubble: synctest.Wait returns when the
// owner goroutine waits, and a sleep moves the time.

import (
	"bytes"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/types/keyenc"
	"github.com/osmiadb/osmia/internal/vfs"
)

// spaceFS is a vfs.FS whose disk has the free space that the test sets.
type spaceFS struct {
	vfs.FS
	mu    sync.Mutex
	avail uint64
}

func (s *spaceFS) Statfs(string) (vfs.DiskSpace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return vfs.DiskSpace{Total: 1 << 40, Avail: s.avail}, nil
}

func (s *spaceFS) set(avail uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.avail = avail
}

// ownerFixed returns the fixed values of the tests of the owner goroutine:
// small data files, a merge of level 0 at two runs, and a background speed
// of 1 MiB/s.
func ownerFixed() base.Fixed {
	f := base.LoadFixed(base.NoMemoryLimit)
	f.DataFileSizeTarget = 1 << 10
	f.DataBlockSizeTarget = 256
	f.BackgroundSpeed = 1 << 20
	f.MemtableSize = 64 << 10
	return f
}

// openOwned opens the store on the storage engine on fsys with the fixed
// values f, on the clock of the operating system, and closes it at the end
// of the test unless the test closed it.
func openOwned(t *testing.T, fsys vfs.FS, f base.Fixed, onBroken func(error)) *kv.EngineStore {
	t.Helper()
	s, err := kv.OpenEngineWith(fsys, "kv", kv.EngineOptions{OnBroken: onBroken, Clock: clock.Real{}, Group: keyenc.Group}, &f, false)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil && !errors.Is(err, kv.ErrClosed) {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// stats returns the numbers of the metrics of s.
func stats(t *testing.T, s *kv.EngineStore) kv.EngineStats {
	t.Helper()
	st, err := s.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	return st
}

// writeKeys writes n keys from the number first, each in a batch with an
// applied record, with a value of 40 bytes.
func writeKeys(t *testing.T, s kv.Store, first, n int) {
	t.Helper()
	for i := first; i < first+n; i++ {
		var b kv.Batch
		b.Set(fmt.Appendf(nil, "key %05d", i), bytes.Repeat([]byte{'v'}, 40))
		b.SetApplied(fmt.Appendf(nil, "batch %d", i))
		write(t, s, &b)
	}
}

// TestTheOwnerWaitsBetweenBackgroundStepsAtTheBackgroundSpeed flushes two
// runs of level 0. The merge of level 0 that follows is not urgent, so the
// owner goroutine waits for the bytes of the second flush divided by the
// background speed, and then merges. A Write that freezes no memtable does
// not end the wait. A Flush during the wait runs at once.
func TestTheOwnerWaitsBetweenBackgroundStepsAtTheBackgroundSpeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := ownerFixed()
		s := openOwned(t, vfs.NewMem(), f, nil)
		writeKeys(t, s, 0, 100)
		flush(t, s)
		writeKeys(t, s, 50, 100)
		synctest.Wait()
		before := stats(t, s).StepBytes[0]
		flush(t, s)
		// The owner goroutine counts the bytes of the flush after Flush
		// returned, and then waits, with no time of the bubble between.
		synctest.Wait()
		start := clock.Real{}.Now()
		written := stats(t, s).StepBytes[0] - before
		pace := time.Duration(written) * time.Second / time.Duration(f.BackgroundSpeed)
		if st := stats(t, s); st.Level0Runs != 2 || pace <= 2*time.Millisecond {
			t.Fatalf("after the second flush, Stats = %+v, and the wait is %s: want two runs, and a wait of more than 2 ms", st, pace)
		}
		writeKeys(t, s, 1000, 1)
		sleep(t, pace-time.Millisecond)
		synctest.Wait()
		if got := stats(t, s).Level0Runs; got != 2 {
			t.Fatalf("%s after the flush, before the end of the wait of %s, level 0 has %d runs, want the two runs that wait for their merge", clock.Real{}.Now().Sub(start), pace, got)
		}
		writeKeys(t, s, 2000, 1)
		at := clock.Real{}.Now()
		flush(t, s)
		if d := (clock.Real{}).Now().Sub(at); d != 0 {
			t.Fatalf("a Flush during the wait took %s, want no time", d)
		}
		sleep(t, 2*time.Millisecond)
		synctest.Wait()
		if got := stats(t, s).Level0Runs; got != 0 {
			t.Fatalf("after the end of the wait, level 0 has %d runs, want none after the merge", got)
		}
		if got := stats(t, s).StepBytes[1]; got == 0 {
			t.Fatal("the merge of level 0 wrote no bytes")
		}
	})
}

// TestTheOwnerRunsTheRewriteAtItsTime deletes a range that narrows a data
// file. The flush of the deletion runs at once. The rewrite of the file runs
// when the time of the deletion is RewriteStartAge old, and not before, with
// no other call.
func TestTheOwnerRunsTheRewriteAtItsTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := ownerFixed()
		s := openOwned(t, vfs.NewMem(), f, nil)
		writeKeys(t, s, 0, 100)
		flush(t, s)
		var b kv.Batch
		b.DeleteRange([]byte("key 00010"), []byte("key 00012"))
		write(t, s, &b)
		synctest.Wait()
		if st := stats(t, s); st.DeletedDataFiles != 1 || st.WriteBufferRangeDeletions != 0 {
			t.Fatalf("after the flush of the deletion, Stats = %+v, want one file that waits for its rewrite", st)
		}
		sleep(t, f.RewriteStartAge-time.Second)
		synctest.Wait()
		if st := stats(t, s); st.DeletedDataFiles != 1 || st.DeletedDataOldestAge != f.RewriteStartAge-time.Second {
			t.Fatalf("before the time of the rewrite, Stats = %+v, want the file that waits", st)
		}
		sleep(t, time.Second)
		synctest.Wait()
		if st := stats(t, s); st.DeletedDataFiles != 0 || st.StepBytes[3] == 0 {
			t.Fatalf("at the time of the rewrite, Stats = %+v, want the file rewritten", st)
		}
	})
}

// TestTheOwnerStartsAStepWhenTheSpaceComesBack freezes a memtable on a disk
// with no free space. The owner goroutine does not start the flush, and the
// store does not break. When the space comes back, the owner starts the
// flush after the time of its next look, with no other call. The Close of a
// View makes the owner look at once.
func TestTheOwnerStartsAStepWhenTheSpaceComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fsys := &spaceFS{FS: vfs.NewMem()}
		s := openOwned(t, fsys, ownerFixed(), nil)
		writeKeys(t, s, 0, 10)
		if err := s.Freeze(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		durable := func() []byte {
			t.Helper()
			rec, err := s.DurableApplied()
			if err != nil {
				t.Fatalf("DurableApplied: %v", err)
			}
			return rec
		}
		if rec := durable(); rec != nil {
			t.Fatalf("with no free space, the durable applied record is %q, want none", rec)
		}
		fsys.set(1 << 40)
		sleep(t, time.Second-time.Millisecond)
		synctest.Wait()
		if rec := durable(); rec != nil {
			t.Fatalf("before the next look at the free space, the durable applied record is %q, want none", rec)
		}
		sleep(t, time.Millisecond)
		synctest.Wait()
		if rec := durable(); string(rec) != "batch 9" {
			t.Fatalf("after the space came back, the durable applied record is %q, want \"batch 9\"", rec)
		}

		fsys.set(0)
		writeKeys(t, s, 10, 1)
		if err := s.Freeze(); err != nil {
			t.Fatal(err)
		}
		v := view(t, s)
		synctest.Wait()
		fsys.set(1 << 40)
		if err := v.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if rec := durable(); string(rec) != "batch 10" {
			t.Fatalf("after the Close of a View with the space back, the durable applied record is %q, want \"batch 10\"", rec)
		}
	})
}

// TestAWriteThatWaitsCountsItsStall fills the active memtable while a frozen
// memtable waits for a flush that has no room. The next Write waits until
// the space comes back, and the store counts the time of its wait.
func TestAWriteThatWaitsCountsItsStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fsys := &spaceFS{FS: vfs.NewMem()}
		f := ownerFixed()
		f.MemtableSize = 16 << 10
		s := openOwned(t, fsys, f, nil)
		i := 0
		for stats(t, s).WriteBufferBytes < 2*f.MemtableSize {
			writeKeys(t, s, i, 1)
			i++
		}
		done := make(chan error, 1)
		go func() {
			var b kv.Batch
			b.Set([]byte("last"), nil)
			done <- s.Write(&b)
		}()
		synctest.Wait()
		sleep(t, 1500*time.Millisecond)
		fsys.set(1 << 40)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := stats(t, s).WriteStall; got != 2*time.Second {
			t.Fatalf("the Write waited %s, want the 2 s until the owner looked at the space again after it came back", got)
		}
	})
}

// TestTheCacheIsAQuarterOfTheMemoryLimit opens the store with a memory limit
// of the Go runtime. The cache of blocks takes a quarter of it.
func TestTheCacheIsAQuarterOfTheMemoryLimit(t *testing.T) {
	old := debug.SetMemoryLimit(4 << 30)
	t.Cleanup(func() { debug.SetMemoryLimit(old) })
	s, err := kv.OpenEngine(vfs.NewMem(), "kv", kv.EngineOptions{Clock: clock.Real{}, Group: keyenc.Group})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	if got := s.Fixed().BlockCacheSize; got != 1<<30 {
		t.Fatalf("the cache of blocks with a memory limit of 4 GiB is %d bytes, want 1 GiB", got)
	}
}

// TestOpenEngineNeedsAClockAndGroups opens the store with no clock, and with
// no function for the groups. Each open fails.
func TestOpenEngineNeedsAClockAndGroups(t *testing.T) {
	for _, o := range []kv.EngineOptions{{Group: keyenc.Group}, {Clock: clock.Real{}}} {
		if s, err := kv.OpenEngine(vfs.NewMem(), "kv", o); err == nil {
			t.Errorf("OpenEngine with the options %+v succeeded, want an error", o)
			if cerr := s.Close(); cerr != nil {
				t.Error(cerr)
			}
		}
	}
}

// TestTheStatsOfTheStoreCountItsFiles checks the numbers of the metrics of
// the store against its directory after flushes and a merge.
func TestTheStatsOfTheStoreCountItsFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fsys := vfs.NewMem()
		s := openOwned(t, fsys, ownerFixed(), nil)
		writeKeys(t, s, 0, 100)
		flush(t, s)
		writeKeys(t, s, 50, 100)
		flush(t, s)
		sleep(t, time.Minute)
		synctest.Wait()
		names, err := fsys.List("kv")
		if err != nil {
			t.Fatal(err)
		}
		data, manifests := 0, 0
		var manifestSize int64
		for _, n := range names {
			switch {
			case bytes.HasSuffix([]byte(n), []byte(".data")):
				data++
			case bytes.HasSuffix([]byte(n), []byte(".manifest")):
				manifests++
				info, err := fsys.Stat("kv/" + n)
				if err != nil {
					t.Fatal(err)
				}
				manifestSize = info.Size()
			}
		}
		st := stats(t, s)
		if st.DataFiles != data || st.ValueFiles != 0 || manifests != 1 || int64(st.ManifestBytes) != manifestSize ||
			st.StepBytes[0] == 0 || st.StepBytes[1] == 0 || st.Level0Runs != 0 || st.MergePendingBytes != 0 {
			t.Fatalf("Stats = %+v, and the directory has %d data files and %d manifests of %d bytes", st, data, manifests, manifestSize)
		}
		if got, want := s.WaitingRanges(), st.DeletedDataFiles; got != want {
			t.Fatalf("WaitingRanges = %d, want the %d files that wait for their rewrite", got, want)
		}
		if got := s.StepBytesMax(); got < base.LoadFixed(base.NoMemoryLimit).StepBytesWorst {
			t.Fatalf("StepBytesMax = %d, want at least StepBytesWorst", got)
		}
	})
}
