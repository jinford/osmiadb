package wal

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// recover reads the snapshot and the segments of the directory, checks them,
// and makes the Log continue after the last whole frame. It finishes what a
// crash stopped: it removes the files that the Log did not rename yet, removes
// the segments that the snapshot replaced, and cuts the torn tail of the last
// segment. When the directory has no segment, it makes the first one.
func (l *Log) recover() error {
	names, err := l.fsys.List(l.dir)
	if err != nil {
		return fmt.Errorf("list the WAL directory: %w", err)
	}
	var firsts []statemachine.LSN
	hasSnapshot, changed := false, false
	for _, name := range names {
		if base, ok := strings.CutSuffix(name, tmpSuffix); ok {
			if _, seg := parseSegmentName(base); seg || base == snapshotName {
				if err := l.fsys.Remove(filepath.Join(l.dir, name)); err != nil {
					return writeFailed(fmt.Errorf("remove the file %s that the WAL did not finish: %w", name, err))
				}
				changed = true
			}
			continue
		}
		if name == snapshotName {
			hasSnapshot = true
		} else if first, ok := parseSegmentName(name); ok {
			// List sorts the names, and the names of the segments have the
			// same length, so firsts is in LSN order.
			firsts = append(firsts, first)
		}
	}
	if hasSnapshot {
		if l.snapshot, err = l.readSnapshot(); err != nil {
			return err
		}
	}
	snap := l.snapshot.LSN

	// A segment before the last one ends before the next one starts. When the
	// snapshot holds all of its entries, a crash stopped SaveSnapshot before
	// it removed the segment.
	k := 0
	for k < len(firsts)-1 && firsts[k+1]-1 <= snap {
		path := l.segmentPath(firsts[k])
		if err := l.fsys.Remove(path); err != nil {
			return writeFailed(fmt.Errorf("remove the WAL segment %s, whose entries are all in the snapshot at LSN %d: %w", path, snap, err))
		}
		k++
		changed = true
	}
	firsts = firsts[k:]
	if changed {
		if err := syncDir(l.fsys, l.dir); err != nil {
			return err
		}
	}

	if len(firsts) == 0 {
		if snap > 0 {
			return corrupted(fmt.Errorf("the WAL has a snapshot at LSN %d and no segment", snap))
		}
		seg, f, err := l.createSegment(1)
		if err != nil {
			return err
		}
		l.segments, l.file, l.next = []*segment{seg}, f, 1
		return nil
	}
	if firsts[0] > snap+1 {
		return corrupted(fmt.Errorf("the entries from LSN %d to LSN %d are missing: the snapshot holds the entries up to LSN %d, and the first WAL segment starts at LSN %d", snap+1, firsts[0]-1, snap, firsts[0]))
	}
	next := firsts[0]
	for i, first := range firsts {
		path := l.segmentPath(first)
		if first != next {
			return corrupted(fmt.Errorf("the WAL segment %s starts at LSN %d, and the segment before it ends at LSN %d", path, first, next-1))
		}
		isLast := i == len(firsts)-1
		seg, err := l.recoverSegment(path, first, isLast)
		if err != nil {
			return err
		}
		l.segments = append(l.segments, seg)
		next = seg.last + 1
	}
	last := next - 1
	if last < snap {
		return corrupted(fmt.Errorf("the entries from LSN %d to LSN %d are missing: the snapshot holds the entries up to LSN %d, and the last WAL segment ends at LSN %d", last+1, snap, snap, last))
	}
	l.next, l.committed = next, last
	return nil
}

// recoverSegment checks the segment at path, and returns it. For the last
// segment, it cuts the torn tail, and opens the segment for writing.
func (l *Log) recoverSegment(path string, first statemachine.LSN, isLast bool) (*segment, error) {
	data, err := vfs.ReadFile(l.fsys, path)
	if err != nil {
		return nil, corrupted(fmt.Errorf("read the WAL segment %s: %w", path, err))
	}
	s, err := scanSegment(data, first, isLast)
	if err != nil {
		return nil, fmt.Errorf("check the WAL segment %s: %w", path, err)
	}
	seg := &segment{path: path, first: first, start: s.start, end: s.end, last: s.last}
	if !isLast {
		return seg, nil
	}
	f, err := l.fsys.OpenReadWrite(path)
	if err != nil {
		return nil, writeFailed(fmt.Errorf("open the last WAL segment %s for writing: %w", path, err))
	}
	if s.torn {
		// The bytes of the torn tail are not committed, and the next frame
		// takes their place.
		err := f.Truncate(s.end)
		if err == nil {
			err = f.Sync()
		}
		if err != nil {
			err = writeFailed(fmt.Errorf("cut the torn tail of the last WAL segment %s at offset %d: %w", path, s.end, err))
			if cerr := f.Close(); cerr != nil {
				err = errors.Join(err, fmt.Errorf("close the last WAL segment %s: %w", path, cerr))
			}
			return nil, err
		}
	}
	l.file = f
	return seg, nil
}

// readSnapshot reads the snapshot file, and checks it.
func (l *Log) readSnapshot() (statemachine.Snapshot, error) {
	path := filepath.Join(l.dir, snapshotName)
	data, err := vfs.ReadFile(l.fsys, path)
	if err != nil {
		return statemachine.Snapshot{}, corrupted(fmt.Errorf("read the snapshot file %s: %w", path, err))
	}
	s, err := decodeSnapshot(data)
	if err != nil {
		return statemachine.Snapshot{}, fmt.Errorf("check the snapshot file %s: %w", path, err)
	}
	return s, nil
}
