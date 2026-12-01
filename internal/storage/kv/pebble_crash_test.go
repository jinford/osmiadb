//go:build osmiatest

package kv_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// history is a list of batches, and the state of a Store after each prefix
// of the list.
type history struct {
	batches []*kv.Batch
	// states[n] is the state after the first n batches.
	states []state
}

// state is what a Store holds: its keys and values in the order of the
// keys, and its applied record.
type state struct {
	pairs   []pair
	applied string
}

// newHistory returns a history of n batches that set, delete, and delete
// ranges of keys. Each batch sets the key "n" to its number, so a state names
// the last batch in it. Some batches have no applied record. The values are
// large enough that Pebble flushes on its own with the small thresholds.
func newHistory(n int) *history {
	key := func(i int) string { return fmt.Sprintf("k%03d", i) }
	h := &history{states: []state{{}}}
	keys := map[string]string{}
	applied := ""
	for i := range n {
		var b kv.Batch
		value := strings.Repeat(strconv.Itoa(i), 400/len(strconv.Itoa(i)))
		b.Set([]byte(key(i)), []byte(value))
		keys[key(i)] = value
		b.Set([]byte("n"), []byte(strconv.Itoa(i)))
		keys["n"] = strconv.Itoa(i)
		if i%4 == 3 {
			b.Delete([]byte(key(i - 2)))
			delete(keys, key(i-2))
		}
		if i%10 == 9 {
			b.DeleteRange([]byte(key(i-7)), []byte(key(i-4)))
			for k := range keys {
				if k >= key(i-7) && k < key(i-4) {
					delete(keys, k)
				}
			}
		}
		if i%7 != 6 {
			applied = "batch " + strconv.Itoa(i)
			b.SetApplied([]byte(applied))
		}
		h.batches = append(h.batches, &b)
		var pairs []pair
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			pairs = append(pairs, pair{k, keys[k]})
		}
		h.states = append(h.states, state{pairs: pairs, applied: applied})
	}
	return h
}

// check fails the test unless s holds the state after the first n batches
// of the history for some n, with n at least floor. It returns n.
func (h *history) check(t *testing.T, s kv.Store, floor int, where string) int {
	t.Helper()
	got := state{pairs: scan(t, s, nil, nil)}
	record, err := s.Applied()
	if err != nil {
		t.Fatalf("%s: Applied: %v", where, err)
	}
	got.applied = string(record)
	n := 0
	if i := slices.IndexFunc(got.pairs, func(p pair) bool { return p.key == "n" }); i >= 0 {
		last, err := strconv.Atoi(got.pairs[i].value)
		if err != nil || last < 0 || last >= len(h.batches) {
			t.Fatalf("%s: the key \"n\" has the value %q, which names no batch", where, got.pairs[i].value)
		}
		n = last + 1
	}
	want := h.states[n]
	if !slices.Equal(got.pairs, want.pairs) || got.applied != want.applied {
		t.Fatalf("%s: the store holds %q with the applied record %q, want the state after %d batches, %q with %q: the store holds a part of a batch", where, got.pairs, got.applied, n, want.pairs, want.applied)
	}
	if n < floor {
		t.Fatalf("%s: the store holds %d batches, want at least the %d batches that a Flush made durable", where, n, floor)
	}
	return n
}

// durable is a point of a recording after which a Flush made the first
// batches of a history durable.
type durable struct {
	// boundary is the boundary of the recording when the Flush returned.
	boundary int
	// batches is the number of batches that the Flush made durable.
	batches int
}

// floor returns the number of batches that a Flush made durable before the
// boundary.
func floor(points []durable, boundary int) int {
	n := 0
	for _, p := range points {
		if p.boundary <= boundary {
			n = max(n, p.batches)
		}
	}
	return n
}

// TestContractACrashKeepsWholeBatchesInOrder writes a history of batches
// with the small thresholds, so that Pebble flushes and compacts on its own
// between the calls of Flush. Then it crashes the disk at each boundary of
// the recording, and opens the Store again. A crash loses the operations that
// were not synced, keeps them, or keeps them with a torn last write. Each
// time, the Store holds the first batches of the history up to some batch,
// and no part of a later batch. It holds at least the batches that a Flush
// made durable before the crash, and its applied record is the one of the
// last batch that had one.
func TestContractACrashKeepsWholeBatchesInOrder(t *testing.T) {
	h := newHistory(60)
	rec := vfs.NewRecording(vfs.NewMem())
	flushed := testport.SceneCount(sceneMemTableFlushed)
	testport.SetSmallThresholds(true)
	s, err := kv.Open(rec, "kv", kv.Options{})
	testport.SetSmallThresholds(false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var points []durable
	for i, b := range h.batches {
		write(t, s, b)
		if i == 20 || i == 45 {
			flush(t, s)
			points = append(points, durable{len(rec.Ops()), i + 1})
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	points = append(points, durable{len(rec.Ops()), len(h.batches)})
	if testport.SceneCount(sceneMemTableFlushed) == flushed {
		t.Fatal("Pebble flushed no full memtable on its own, so the test checks no crash during such a flush")
	}

	ops := rec.Ops()
	crashes := []struct {
		name string
		// crash returns the Crash at a boundary.
		crash func(boundary int) vfs.Crash
	}{
		{"lose the operations that were not synced", func(int) vfs.Crash { return vfs.LoseUnsynced }},
		{"keep the operations that were not synced", func(int) vfs.Crash { return vfs.KeepUnsynced }},
		{"keep the operations that were not synced, with a torn last write", func(b int) vfs.Crash { return tornLastWrite(ops[:b]) }},
	}
	for _, c := range crashes {
		t.Run(c.name, func(t *testing.T) {
			for b := range len(ops) + 1 {
				disk, err := rec.Crash(b, c.crash(b))
				if err != nil {
					t.Fatalf("Crash at boundary %d: %v", b, err)
				}
				where := fmt.Sprintf("after a crash at boundary %d of %d", b, len(ops))
				s, err := kv.Open(disk, "kv", kv.Options{})
				if err != nil {
					t.Fatalf("%s: Open: %v", where, err)
				}
				h.check(t, s, floor(points, b), where)
				if err := s.Close(); err != nil {
					t.Fatalf("%s: Close: %v", where, err)
				}
			}
		})
	}
}

// sceneMemTableFlushed is the scene of a flush of a memtable that became
// full, while no call of Flush runs.
const sceneMemTableFlushed = "memtable_flushed"

// tornLastWrite returns the Crash after the operations ops that keeps each
// operation that was not synced, but keeps only the first half of the data
// of the last write, when that write was not synced.
func tornLastWrite(ops []vfs.Op) vfs.Crash {
	last := -1
	for i, op := range ops {
		if op.Kind == vfs.OpWrite && len(op.Data) >= 2 {
			last = i
		}
	}
	return func(i int, op vfs.Op) vfs.Fate {
		if i == last {
			return vfs.Fate{Keep: true, Torn: len(op.Data) / 2}
		}
		return vfs.Fate{Keep: true}
	}
}

// TestContractAFailedWriteKeepsWhatAFlushMadeDurable makes a sync of a file
// of the tables fail during a Flush. The Flush fails with the mark of a
// failed write, every later call of the Store returns the same error, and
// the Store tells its owner once. No write and no sync reaches the disk
// after the failure. Then the disk crashes, and loses what it did not sync.
// A Store that opens on it holds every batch that the Flush before the
// failure made durable.
//
// A View from before the batches stays open, so that the Store starts no
// compaction of the ranges that the batches delete. A write of such a
// compaction could begin before the failure and reach the disk after it.
func TestContractAFailedWriteKeepsWhatAFlushMadeDurable(t *testing.T) {
	h := newHistory(20)
	rec := vfs.NewRecording(vfs.NewMem())
	var failing atomic.Bool
	// failed is the number of the operations that failed, and later is the
	// number of the writes and the syncs that came to the disk after the
	// first failure.
	var failed, later atomic.Int64
	fsys := vfs.NewFault(rec, func(class vfs.Class, path string) error {
		switch {
		case failing.Load() && class == vfs.ClassSync && strings.HasSuffix(path, ".sst"):
			failed.Add(1)
			return errDisk
		case failed.Load() > 0 && class != vfs.ClassRead:
			later.Add(1)
		}
		return nil
	})
	told := make(chan error, 8)
	s, err := kv.Open(fsys, "kv", kv.Options{OnBroken: func(err error) { told <- err }})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	view(t, s)
	for _, b := range h.batches[:10] {
		write(t, s, b)
	}
	flush(t, s)
	for _, b := range h.batches[10:] {
		write(t, s, b)
	}
	failing.Store(true)
	if err := s.Flush(); !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
		t.Fatalf("Flush returned %v, want %v with the mark of a failed write", err, errDisk)
	}
	if err := <-told; !errors.Is(err, errDisk) || !errors.Is(err, diskerr.ErrWriteFailed) {
		t.Errorf("the Store told its owner of %v, want %v with the mark of a failed write", err, errDisk)
	}
	calls := map[string]error{
		"Get":     func() error { _, _, err := s.Get([]byte("n")); return err }(),
		"Scan":    s.Scan(nil, nil, func([]byte, []byte) error { return nil }),
		"Write":   s.Write(h.batches[0]),
		"Applied": func() error { _, err := s.Applied(); return err }(),
		"Flush":   s.Flush(),
		"Close":   s.Close(),
	}
	for name, err := range calls {
		if !errors.Is(err, errDisk) {
			t.Errorf("%s after the failed Flush returned %v, want %v", name, err, errDisk)
		}
	}
	if n := len(told); n != 0 {
		t.Errorf("the Store told its owner %d times, want 1", 1+n)
	}
	if n := failed.Load(); n != 1 {
		t.Errorf("the disk failed %d operations, want 1: the Store tried the failed operation again", n)
	}
	if n := later.Load(); n != 0 {
		t.Errorf("%d writes and syncs came to the disk after the failure, want 0", n)
	}

	disk, err := rec.Crash(len(rec.Ops()), vfs.LoseUnsynced)
	if err != nil {
		t.Fatalf("Crash: %v", err)
	}
	h.check(t, open(t, kv.Open, disk), 10, "after the failed write and a crash")
}
