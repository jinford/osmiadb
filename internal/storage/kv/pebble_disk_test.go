//go:build osmiatest

package kv_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/vfs"
)

// TestWriteIsDurableOnlyAfterFlush crashes the disk after a Write, and after
// a Flush. Pebble has no write-ahead log, so only the Flush keeps the batch.
func TestWriteIsDurableOnlyAfterFlush(t *testing.T) {
	rec := vfs.NewRecording(vfs.NewMem())
	s := open(t, kv.Open, rec)
	var b kv.Batch
	b.Set([]byte("a"), []byte("1"))
	b.SetApplied([]byte("record"))
	write(t, s, &b)

	afterCrash := func(t *testing.T) kv.Store {
		t.Helper()
		disk, err := rec.Crash(len(rec.Ops()), vfs.LoseUnsynced)
		if err != nil {
			t.Fatalf("Crash: %v", err)
		}
		return open(t, kv.Open, disk)
	}
	t.Run("after Write", func(t *testing.T) {
		s := afterCrash(t)
		checkGet(t, s, "a", nil)
		if got, err := s.Applied(); err != nil || got != nil {
			t.Errorf("Applied = %q, %v, want nil, nil", got, err)
		}
	})
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	t.Run("after Flush", func(t *testing.T) {
		s := afterCrash(t)
		checkGet(t, s, "a", ptr("1"))
		if got, err := s.Applied(); err != nil || string(got) != "record" {
			t.Errorf("Applied = %q, %v, want \"record\", nil", got, err)
		}
	})
}

// errDisk is the error of the disk in the tests of failures.
var errDisk = errors.New("the disk failed on purpose")

// TestAFailedFlushBreaksTheStore makes the writes or the syncs of the disk
// fail during a Flush. The Flush fails, and every later call returns the same
// error, because the Store no longer knows what the disk holds. The disk
// fails only one operation: the Store does not try it again, because a second
// try of a failed sync can succeed and still lose the data.
func TestAFailedFlushBreaksTheStore(t *testing.T) {
	cases := []struct {
		name  string
		class vfs.Class
		// file is in the paths of the operations that fail. An empty file
		// is in every path.
		file string
	}{
		{"a write", vfs.ClassWrite, ""},
		{"a sync", vfs.ClassSync, ""},
		{"a write of the MANIFEST", vfs.ClassWrite, "MANIFEST"},
		{"a sync of the MANIFEST", vfs.ClassSync, "MANIFEST"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var failing atomic.Bool
			var failed atomic.Int64
			fsys := vfs.NewFault(vfs.NewMem(), func(class vfs.Class, path string) error {
				if failing.Load() && class == c.class && strings.Contains(path, c.file) {
					failed.Add(1)
					return errDisk
				}
				return nil
			})
			s, err := kv.Open(fsys, "kv", kv.Options{})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			var b kv.Batch
			b.Set([]byte("a"), []byte("1"))
			write(t, s, &b)
			failing.Store(true)
			if err := s.Flush(); !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) || errors.Is(err, diskerr.ErrDataCorrupted) {
				t.Fatalf("Flush returned %v, want %v with the mark of a failed write", err, errDisk)
			}
			calls := map[string]error{
				"Get":     func() error { _, _, err := s.Get([]byte("a")); return err }(),
				"Scan":    s.Scan(nil, nil, func([]byte, []byte) error { return nil }),
				"Write":   s.Write(&b),
				"Applied": func() error { _, err := s.Applied(); return err }(),
				"Flush":   s.Flush(),
				"Close":   s.Close(),
			}
			for name, err := range calls {
				if !errors.Is(err, errDisk) {
					t.Errorf("%s after the failed Flush returned %v, want %v", name, err, errDisk)
				}
			}
			if n := failed.Load(); n != 1 {
				t.Errorf("the disk failed %d operations, want 1: the Store tried the failed operation again", n)
			}
		})
	}
}

// TestAFailedFlushTellsTheOwnerWhileAWriteWaits makes a Write wait for a
// flush, and then makes the flush fail. The Store does not try the flush
// again, so the Write does not return. The goroutine that meets the failure
// tells the owner of the Store, once, with the mark of a failed write, so the
// owner does not need the Write to return. The disk fails only that one
// operation, and the Store closes while the Write waits.
func TestAFailedFlushTellsTheOwnerWhileAWriteWaits(t *testing.T) {
	release := make(chan struct{})
	var failing atomic.Bool
	var failed atomic.Int64
	fsys := vfs.NewFault(vfs.NewMem(), func(c vfs.Class, path string) error {
		if failing.Load() && c == vfs.ClassWrite && strings.HasSuffix(path, ".sst") {
			<-release
			failed.Add(1)
			return errDisk
		}
		return nil
	})
	told := make(chan error, 8)
	s, err := kv.Open(fsys, "kv", kv.Options{OnBroken: func(err error) { told <- err }})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	failing.Store(true)
	// Pebble flushes a batch that is larger than half of its memory for
	// writes on its own. The flush waits in the disk until release closes.
	write(t, s, largeBatch(9<<20))
	// Pebble has too much data to flush now, so it makes the next large
	// batch wait for the flush. The test does not wait for that Write.
	stalled := writeStalls()
	//testcheck:allow this Write waits for the flush, and the test goes on while it waits
	go func() { _ = s.Write(largeBatch(3 << 20)) }()
	for writeStalls() == stalled {
		runtime.Gosched()
	}
	close(release)
	if err := <-told; !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
		t.Errorf("the Store told its owner of %v, want %v with the mark of a failed write", err, errDisk)
	}
	if err := s.Close(); !errors.Is(err, errDisk) {
		t.Errorf("Close after the failed flush returned %v, want %v", err, errDisk)
	}
	if n := len(told); n != 0 {
		t.Errorf("the Store told its owner %d times, want 1", 1+n)
	}
	if n := failed.Load(); n != 1 {
		t.Errorf("the disk failed %d operations, want 1: the Store tried the failed operation again", n)
	}
}

// TestAFailedFlushInTheBackgroundTellsTheOwner makes a flush that Pebble
// starts on its own fail, while no method of the Store runs. No method
// returns the error then, so the Store tells its owner: the goroutine that
// meets the failure calls OnBroken, once, with the mark of a failed write.
// The disk fails only that one operation.
func TestAFailedFlushInTheBackgroundTellsTheOwner(t *testing.T) {
	cases := []struct {
		name  string
		class vfs.Class
		// file is in the paths of the operations that fail.
		file string
	}{
		{"a write", vfs.ClassWrite, ".sst"},
		{"a sync", vfs.ClassSync, ".sst"},
		{"a write of the MANIFEST", vfs.ClassWrite, "MANIFEST"},
		{"a sync of the MANIFEST", vfs.ClassSync, "MANIFEST"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The first operation of the case waits in the disk until
			// release closes, and then fails.
			started, release := make(chan struct{}), make(chan struct{})
			var failing atomic.Bool
			var failed atomic.Int64
			fsys := vfs.NewFault(vfs.NewMem(), func(class vfs.Class, path string) error {
				if failing.Load() && class == c.class && strings.Contains(path, c.file) {
					if failed.Add(1) == 1 {
						close(started)
					}
					<-release
					return errDisk
				}
				return nil
			})
			told := make(chan error, 8)
			s, err := kv.Open(fsys, "kv", kv.Options{OnBroken: func(err error) { told <- err }})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			failing.Store(true)
			// Pebble flushes on its own when it has 2 MiB to flush, which
			// the first three batches give it. It makes a write wait only
			// when it has 8 MiB, so each Write of the four batches returns.
			for range 4 {
				write(t, s, largeBatch(1<<20))
			}
			<-started
			select {
			case err := <-told:
				t.Fatalf("the Store told its owner of %v before the disk failed", err)
			default:
			}
			close(release)
			if err := <-told; !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
				t.Errorf("the Store told its owner of %v, want %v with the mark of a failed write", err, errDisk)
			}
			if err := s.Close(); !errors.Is(err, errDisk) {
				t.Errorf("Close after the failed flush returned %v, want %v", err, errDisk)
			}
			if n := len(told); n != 0 {
				t.Errorf("the Store told its owner %d times, want 1", 1+n)
			}
			if n := failed.Load(); n != 1 {
				t.Errorf("the disk failed %d operations, want 1: the Store tried the failed operation again", n)
			}
		})
	}
}

// largeBatch returns a batch of about size bytes.
func largeBatch(size int) *kv.Batch {
	var b kv.Batch
	b.Set([]byte("large"), bytes.Repeat([]byte{'v'}, size))
	return &b
}

// writeStalls returns the number of goroutines that wait in Pebble with a
// write until Pebble has less data to flush. Pebble does not report the
// wait, so writeStalls finds the function of the wait in the stacks of the
// goroutines.
func writeStalls() int {
	return goroutinesIn(").maybeInduceWriteStall(")
}

// goroutineIn reports whether the stack of the goroutine that calls it has a
// call of the function, which is written as a stack writes it.
func goroutineIn(function string) bool {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, false)
		if n < len(buf) {
			return bytes.Contains(buf[:n], []byte(function))
		}
		buf = make([]byte, 2*len(buf))
	}
}

// goroutinesIn returns the number of goroutines whose stacks have a call of
// each of the functions, which are written as a stack writes them.
func goroutinesIn(functions ...string) int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n == len(buf) {
			buf = make([]byte, 2*len(buf))
			continue
		}
		count := 0
		for g := range bytes.SplitSeq(buf[:n], []byte("\n\n")) {
			in := true
			for _, f := range functions {
				in = in && bytes.Contains(g, []byte(f))
			}
			if in {
				count++
			}
		}
		return count
	}
}

// TestAFailedReadIsCorruptedData makes the reads of the files of the tables
// fail after a Close. A Store that opens again on the files fails to read the
// keys, with the mark of corrupted data.
func TestAFailedReadIsCorruptedData(t *testing.T) {
	var failing atomic.Bool
	fsys := vfs.NewFault(vfs.NewMem(), func(c vfs.Class, path string) error {
		if failing.Load() && c == vfs.ClassRead && strings.HasSuffix(filepath.Base(path), ".sst") {
			return errDisk
		}
		return nil
	})
	s := open(t, kv.Open, fsys)
	var b kv.Batch
	b.Set([]byte("a"), []byte("1"))
	write(t, s, &b)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	failing.Store(true)
	s, err := kv.Open(fsys, "kv", kv.Options{})
	if err != nil {
		if !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrDataCorrupted) {
			t.Fatalf("Open returned %v, want %v with the mark of corrupted data", err, errDisk)
		}
		return
	}
	defer func() {
		if err := s.Close(); err != nil && !errors.Is(err, errDisk) {
			t.Errorf("Close: %v", err)
		}
	}()
	if _, _, err := s.Get([]byte("a")); !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrDataCorrupted) || errors.Is(err, diskerr.ErrWriteFailed) {
		t.Errorf("Get returned %v, want %v with the mark of corrupted data", err, errDisk)
	}
}

// TestACallThatReadsWhenTheStoreBreaksReturns makes a Get wait in its read
// of a file of the tables, breaks the Store with a failed flush, and then
// fails the read. The Get returns the error of the read, with the mark of
// corrupted data. A call of the Store that waits until the process ends would
// block whatever waits for the call. The test waits until the Get returns, or
// until it waits in the guard.
func TestACallThatReadsWhenTheStoreBreaksReturns(t *testing.T) {
	var breaking atomic.Bool
	atRead, release := make(chan struct{}), make(chan struct{})
	fsys := vfs.NewFault(vfs.NewMem(), func(c vfs.Class, path string) error {
		switch {
		case c == vfs.ClassRead && strings.HasSuffix(path, ".sst") && goroutineIn(").Get("):
			atRead <- struct{}{}
			<-release
			return errDisk
		case breaking.Load() && c == vfs.ClassWrite && strings.HasSuffix(path, ".sst"):
			return errDisk
		}
		return nil
	})
	s := open(t, kv.Open, fsys)
	var b kv.Batch
	b.Set([]byte("a"), []byte("1"))
	write(t, s, &b)
	flush(t, s)
	got := make(chan error, 1)
	//testcheck:allow the Get waits in its read while the test breaks the Store
	go func() {
		_, _, err := s.Get([]byte("a"))
		got <- err
	}()
	<-atRead
	breaking.Store(true)
	write(t, s, &b)
	if err := s.Flush(); !errors.Is(err, errDisk) {
		t.Fatalf("Flush with a failed write returned %v, want %v", err, errDisk)
	}
	close(release)
	for len(got) == 0 && goroutinesIn("kv.(*pebbleStore).Get(", "kv.(*guard).stop(") == 0 {
		runtime.Gosched()
	}
	if len(got) == 0 {
		t.Fatal("the Get waits in the guard after its read failed, and does not return")
	}
	if err := <-got; !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrDataCorrupted) {
		t.Errorf("the Get returned %v, want %v with the mark of corrupted data", err, errDisk)
	}
	if err := s.Close(); !errors.Is(err, errDisk) {
		t.Errorf("Close of the broken Store returned %v, want %v", err, errDisk)
	}
}

// TestAFailureOfTheDiskWhileTheStoreOpens makes one operation of the disk
// fail while Open runs: each write, each sync, and each read of the open, one
// at a time, on a new store and on a store with tables. The store fails with
// the mark of a failed write after a failed write or sync, and with the mark
// of corrupted data after a failed read. Pebble panics after some of these
// failures, so the test also checks that nothing panics: a panic ends the
// process without the line of the stop. Open returns the error of such a
// failure, and the store does not also tell its owner of it.
func TestAFailureOfTheDiskWhileTheStoreOpens(t *testing.T) {
	rec := vfs.NewRecording(vfs.NewMem())
	s, err := kv.Open(rec, "kv", kv.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for i := range 3 {
		var b kv.Batch
		b.Set([]byte{byte(i)}, []byte("value"))
		b.SetApplied([]byte{byte(i)})
		write(t, s, &b)
		if err := s.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	disks := []struct {
		name string
		disk func(t *testing.T) *vfs.Mem
	}{
		{"a new store", func(*testing.T) *vfs.Mem { return vfs.NewMem() }},
		{"a store with tables", func(t *testing.T) *vfs.Mem {
			t.Helper()
			disk, err := rec.Crash(len(rec.Ops()), vfs.KeepUnsynced)
			if err != nil {
				t.Fatalf("copy the disk: %v", err)
			}
			return disk
		}},
	}
	classes := []struct {
		class vfs.Class
		mark  error
	}{
		{vfs.ClassWrite, diskerr.ErrWriteFailed},
		{vfs.ClassSync, diskerr.ErrWriteFailed},
		{vfs.ClassRead, diskerr.ErrDataCorrupted},
	}
	for _, d := range disks {
		for _, c := range classes {
			t.Run(d.name+"/"+string(c.class), func(t *testing.T) {
				n := opsOfOpen(t, d.disk(t), c.class)
				if n == 0 && c.class != vfs.ClassRead {
					t.Fatalf("the open made no operation of the class %s", c.class)
				}
				for k := 1; k <= n; k++ {
					failOpen(t, d.disk(t), c.class, k, c.mark)
				}
			})
		}
	}
}

// opsOfOpen returns the number of the operations of the class that Open makes
// on disk. It does not count the lock of the directory: Lock fails when
// another Store holds the directory, which is not a failure of the disk, as in
// the WAL.
func opsOfOpen(t *testing.T, disk *vfs.Mem, class vfs.Class) int {
	t.Helper()
	var opening atomic.Bool
	var n atomic.Int64
	fsys := vfs.NewFault(disk, func(c vfs.Class, path string) error {
		if opening.Load() && c == class && filepath.Base(path) != "LOCK" {
			n.Add(1)
		}
		return nil
	})
	opening.Store(true)
	s, err := kv.Open(fsys, "kv", kv.Options{})
	opening.Store(false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return int(n.Load())
}

// failOpen makes the operation number k of the class fail while Open runs on
// disk. Open fails with an error with mark, or the store fails with it when
// it closes.
func failOpen(t *testing.T, disk *vfs.Mem, class vfs.Class, k int, mark error) {
	t.Helper()
	var opening, failed atomic.Bool
	var seen atomic.Int64
	fsys := vfs.NewFault(disk, func(c vfs.Class, path string) error {
		if opening.Load() && c == class && filepath.Base(path) != "LOCK" && seen.Add(1) == int64(k) {
			failed.Store(true)
			return errDisk
		}
		return nil
	})
	var told atomic.Int64
	opening.Store(true)
	s, err := kv.Open(fsys, "kv", kv.Options{OnBroken: func(error) { told.Add(1) }})
	opening.Store(false)
	if err != nil && told.Load() != 0 {
		t.Errorf("with a failed %s number %d, Open returned %v, and the store also told its owner", class, k, err)
	}
	if err == nil {
		err = s.Close()
	}
	switch {
	case !failed.Load():
		// The open made fewer operations this time, so this one did not
		// run.
	case !errors.Is(err, errDisk) || !errors.Is(err, mark):
		t.Errorf("with a failed %s number %d, the store returned %v, want an error with %v and %v", class, k, err, errDisk, mark)
	}
}
