package kv

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/cockroachdb/pebble/v2"

	"github.com/osmiadb/osmia/internal/testport"
)

// The Store compacts each range that a delete of a range removed, so that
// the space of its keys comes back with no other write and no other call.
// Pebble frees that space only in a compaction of the range after a flush
// of the deletion. It flushes only when its memory for writes fills up, and
// it chooses its own compactions by the amount of the writes. So on a Store
// with few writes, the space would not come back.
//
// A View that was open when the Write of a deletion returned reads the keys
// of the range, and Pebble keeps them on the disk while that View is open.
// A compaction before that View closes would leave the keys. So the range
// waits until each such View closed. Then one goroutine of the Store
// compacts the range.
//
// A compaction that Compact of Pebble asks for moves the keys of the range
// from each level to the next one, and rewrites the files of the next level
// that the moved keys overlap. It never rewrites a file of the last level on
// its own. While a View delays the compaction, the compactions that Pebble
// chooses can move the deletion to the last level, next to the keys that it
// deletes, so Compact alone would leave them there. So the Store first
// writes a delete of the range keys of the range. The Store writes no range
// key, so that delete changes no key that a read sees. Compact flushes it,
// and moves it down level by level to the last one, so the compaction
// rewrites each file that holds a part of the range, and drops the deleted
// keys and the delete of the range keys.
//
// A deletion that a flush made durable can lose its compaction when the
// Store closes, or when the process stops. So when the Store opens, the same
// goroutine first compacts the range of each file of Pebble that holds a
// delete of a range.

// deletedRange is a range of the keys of Pebble whose delete waits for its
// compaction.
type deletedRange struct {
	lower, upper []byte
	// views is the number of the Views that the Store had made when the
	// Write of the delete returned. A View that the Store made later reads
	// the keys without the range, so only an open View whose number is at
	// most views delays the compaction.
	views uint64
}

// maxDeletedRanges is the largest number of deleted ranges that wait for
// their compaction. A delete past it joins the last range that waits, which
// then reaches over both ranges and the keys between them. So a View that
// stays open while many deletes come does not make the list grow with each
// delete. The compaction of the joined range rewrites the keys between the
// two ranges, which costs time, and frees the same space.
const maxDeletedRanges = 1024

// faultReclaimHold is the disk fault that holds the goroutine that compacts
// the deleted ranges after it compacted every range that waited, and after
// Pebble deleted the files that no version of its tables uses. So a test
// outside the process learns that the space came back without a look at the
// disk at a guessed time.
const faultReclaimHold = "reclaim_hold"

// deleted adds the ranges that the batch b deleted to the ranges that wait
// for their compaction, and wakes the goroutine that compacts them. The
// Write of b returned.
func (s *pebbleStore) deleted(b *Batch) {
	var ranges []deletedRange
	for i := range b.ops {
		o := &b.ops[i]
		if o.kind != opDeleteRange {
			continue
		}
		lower, upper := dataKey(b.keyOf(o)), []byte{dataPrefix + 1}
		if end := b.endOf(o); end != nil {
			upper = dataKey(end)
		}
		// An empty range deletes no key, and frees no space.
		if bytes.Compare(lower, upper) < 0 {
			ranges = append(ranges, deletedRange{lower: lower, upper: upper})
		}
	}
	if len(ranges) == 0 {
		return
	}
	s.mu.Lock()
	for _, r := range ranges {
		r.views = s.made
		s.addDeleted(r)
	}
	s.mu.Unlock()
	s.wakeReclaim()
}

// addDeleted adds r to the ranges that wait. The caller holds mu.
func (s *pebbleStore) addDeleted(r deletedRange) {
	n := len(s.waiting)
	if n < maxDeletedRanges {
		s.waiting = append(s.waiting, r)
		return
	}
	last := &s.waiting[n-1]
	if bytes.Compare(r.lower, last.lower) < 0 {
		last.lower = r.lower
	}
	if bytes.Compare(r.upper, last.upper) > 0 {
		last.upper = r.upper
	}
	last.views = max(last.views, r.views)
}

// wakeReclaim wakes the goroutine that compacts the deleted ranges, when it
// waits.
func (s *pebbleStore) wakeReclaim() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// ready removes from the ranges that wait the ones that no open View delays,
// and returns them. The ranges wait in the order of their Writes, so the
// ones that are ready come first.
func (s *pebbleStore) ready() []deletedRange {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldest := s.made + 1
	for v := range s.views {
		oldest = min(oldest, v.number)
	}
	n := 0
	for n < len(s.waiting) && s.waiting[n].views < oldest {
		n++
	}
	out := slices.Clone(s.waiting[:n])
	s.waiting = slices.Delete(s.waiting, 0, n)
	return out
}

func (s *pebbleStore) WaitingRanges() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.waiting)
}

// idle reports whether no deleted range waits.
func (s *pebbleStore) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.waiting) == 0
}

// reclaim compacts the deleted ranges, until ctx ends or the Store breaks.
// It first compacts the ranges of the files that hold a delete of a range
// when the Store opens. It closes reclaimed when it returns.
func (s *pebbleStore) reclaim(ctx context.Context) {
	defer close(s.reclaimed)
	ranges, err := s.durableDeletes()
	if err != nil {
		s.g.fail(err)
		return
	}
	for {
		if !s.compact(ctx, ranges) {
			return
		}
		if len(ranges) > 0 && testport.Enabled && s.idle() && testport.Fault(testport.Disk, faultReclaimHold) {
			s.awaitDeletions(ctx)
			testport.Stall(testport.Disk, faultReclaimHold)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		ranges = s.ready()
	}
}

// awaitDeletions waits until Pebble deleted every file that no version of
// its tables uses, or until ctx ends. Pebble deletes the files that a
// compaction left in a goroutine of its own, after the compaction returned.
// A file that a reader holds becomes such a file when the reader ends. Only
// the test-only build calls it, before the hold.
func (s *pebbleStore) awaitDeletions(ctx context.Context) {
	for {
		// The wait covers the deletions that Pebble queued. Then the metrics
		// count the files that wait for a reader, or for a deletion that
		// Pebble did not queue yet.
		s.db.TestOnlyWaitForCleaning()
		m := s.db.Metrics()
		if m.Table.ObsoleteCount == 0 && m.Table.ZombieCount == 0 && m.BlobFiles.ObsoleteCount == 0 && m.BlobFiles.ZombieCount == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-s.fileDeleted:
		}
	}
}

// compact compacts each range of ranges. It reports false when ctx ended,
// or when a compaction failed, which breaks the Store.
//
// The compaction can flush the memory for writes, so it counts as a flush
// that the Store asked for: such a flush is not a flush of a full memtable.
func (s *pebbleStore) compact(ctx context.Context, ranges []deletedRange) bool {
	if len(ranges) == 0 {
		return true
	}
	if err := s.mark(ranges); err != nil {
		s.g.fail(err)
		return false
	}
	for _, r := range ranges {
		s.flushes.Add(1)
		err := s.db.Compact(ctx, r.lower, r.upper, false)
		s.flushes.Add(-1)
		if ctx.Err() != nil {
			return false
		}
		if err != nil {
			s.g.fail(fmt.Errorf("compact a deleted range of the key-value store in %s: %w", s.dir, markCorruption(err)))
			return false
		}
	}
	return true
}

// mark writes a delete of the range keys of each range of ranges, in one
// batch, so that the compactions of the ranges reach the files of the last
// level. The first compaction flushes them all.
func (s *pebbleStore) mark(ranges []deletedRange) error {
	b := s.db.NewBatch()
	var err error
	for _, r := range ranges {
		if err = b.RangeKeyDelete(r.lower, r.upper, nil); err != nil {
			break
		}
	}
	if err == nil {
		err = s.db.Apply(b, pebble.NoSync)
	}
	if cerr := b.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("mark the deleted ranges of the key-value store in %s for their compaction: %w", s.dir, err)
	}
	return nil
}

// durableDeletes returns the range of each file of Pebble that holds a
// delete of a range. The compactions that free the space of those deletes
// did not run before the Store opened.
func (s *pebbleStore) durableDeletes() ([]deletedRange, error) {
	levels, err := s.db.SSTables(pebble.WithProperties())
	if err != nil {
		return nil, fmt.Errorf("find the deleted ranges of the key-value store in %s: %w", s.dir, markCorruption(err))
	}
	var out []deletedRange
	for _, level := range levels {
		for _, f := range level {
			if f.Properties.NumRangeDeletions == 0 {
				continue
			}
			lower, upper := f.Smallest.UserKey, f.Largest.UserKey
			if bytes.Compare(lower, upper) >= 0 {
				upper = append(bytes.Clone(lower), 0)
			}
			out = append(out, deletedRange{lower: bytes.Clone(lower), upper: bytes.Clone(upper)})
		}
	}
	return out, nil
}

// stopReclaim ends the goroutine that compacts the deleted ranges, and
// waits until it returned or the Store broke. The ranges that still wait get
// their compaction after the next open, from the files that hold their
// deletes.
func (s *pebbleStore) stopReclaim() {
	s.cancelReclaim()
	select {
	case <-s.reclaimed:
	case <-s.g.broken:
	}
}
