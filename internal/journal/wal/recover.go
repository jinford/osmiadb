package wal

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
)

// recover reads the segments of the directory, checks them, and makes the
// Log continue after the last whole frame. It finishes what a crash stopped:
// it removes the segments that the Log did not rename yet, and cuts the torn
// tail of the last segment. When the directory has no segment, it makes the
// first one.
//
// The first segment can start after LSN 1: Checkpointed removed the segments
// before it. It removes them one at a time, the oldest first, and syncs the
// directory after each removal, so a crash leaves no gap between the
// segments.
func (l *Log) recover() error {
	names, err := l.fsys.List(l.dir)
	if err != nil {
		return fmt.Errorf("list the WAL directory: %w", err)
	}
	var firsts []logentry.LSN
	changed := false
	for _, name := range names {
		if base, ok := strings.CutSuffix(name, tmpSuffix); ok {
			if _, seg := parseSegmentName(base); seg {
				if err := l.fsys.Remove(filepath.Join(l.dir, name)); err != nil {
					return writeFailed(fmt.Errorf("remove the file %s that the WAL did not finish: %w", name, err))
				}
				changed = true
			}
			continue
		}
		if first, ok := parseSegmentName(name); ok {
			// List sorts the names, and the names of the segments have the
			// same length, so firsts is in LSN order.
			firsts = append(firsts, first)
		}
	}
	if changed {
		if err := syncDir(l.fsys, l.dir); err != nil {
			return err
		}
	}

	if len(firsts) == 0 {
		seg, f, err := l.createSegment(1)
		if err != nil {
			return err
		}
		l.segments, l.file, l.next = []*segment{seg}, f, 1
		return nil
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
	l.next, l.committed = next, next-1
	return nil
}

// recoverSegment checks the segment at path, and returns it. For the last
// segment, it cuts the torn tail, and opens the segment for writing.
func (l *Log) recoverSegment(path string, first logentry.LSN, isLast bool) (*segment, error) {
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
