package wal

import (
	"bytes"
	"errors"
	"testing"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/statemachine"
)

// buildSegment returns the data of a segment whose first entry has the LSN
// first, with one frame for each group.
func buildSegment(first statemachine.LSN, groups ...[][]byte) []byte {
	data := encodeSegmentHeader(first)
	lsn := first
	for _, g := range groups {
		buf := make([]byte, frameHeaderSize)
		for _, e := range g {
			buf = appendEntry(buf, e)
		}
		sealFrame(buf, lsn, len(g))
		data = append(data, buf...)
		lsn += statemachine.LSN(len(g))
	}
	return data
}

// splitGroups splits b into groups of entries, so that a fuzz input gives a
// segment. Each byte that is 0xff ends a group, and each byte that is 0xfe
// ends an entry.
func splitGroups(b []byte) [][][]byte {
	var groups [][][]byte
	for g := range bytes.SplitSeq(b, []byte{0xff}) {
		groups = append(groups, bytes.Split(g, []byte{0xfe}))
	}
	return groups
}

// FuzzScanSegment checks that scanSegment does not fail in other ways than
// with an error on any data, and that what it accepts is consistent.
func FuzzScanSegment(f *testing.F) {
	valid := buildSegment(5, [][]byte{[]byte("a")}, [][]byte{[]byte("bc"), nil, []byte("def")})
	f.Add(valid, true)
	f.Add(valid, false)
	f.Add(valid[:len(valid)-3], true)
	f.Add(append(bytes.Clone(valid), make([]byte, 40)...), true)
	f.Add(encodeSegmentHeader(5), false)
	f.Add([]byte{}, true)
	f.Fuzz(func(t *testing.T, data []byte, isLast bool) {
		s, err := scanSegment(data, 5, isLast)
		if err != nil {
			var ev *errFormatVersion
			if !errors.Is(err, loglayer.ErrDataCorrupted) && !errors.As(err, &ev) {
				t.Fatalf("scanSegment = %v, want an error of corrupted data or of the format version", err)
			}
			return
		}
		switch {
		case s.start < segmentHeaderSize || s.start > s.end || s.end > int64(len(data)):
			t.Fatalf("scanSegment of %d bytes returned the frames from %d to %d", len(data), s.start, s.end)
		case s.torn && !isLast:
			t.Fatal("scanSegment found a torn tail in a segment that is not the last")
		case !s.torn && s.end != int64(len(data)):
			t.Fatalf("scanSegment of %d bytes returned the frames up to %d, and no torn tail", len(data), s.end)
		case s.last < 4:
			t.Fatalf("scanSegment returned the last LSN %d, before the first LSN 5", s.last)
		}
	})
}

// FuzzScanSegmentCutsATornTail checks that scanSegment takes a segment that
// a crash cut at any byte for a torn tail, and keeps every frame before the
// cut.
func FuzzScanSegmentCutsATornTail(f *testing.F) {
	f.Add([]byte("a\xfeb\xffcd"), uint16(50))
	f.Add([]byte("abc"), uint16(0))
	f.Add([]byte("\xff\xff\x00\x00\xfe"), uint16(70))
	f.Fuzz(func(t *testing.T, input []byte, cut uint16) {
		groups := splitGroups(input)
		data := buildSegment(1, groups...)
		at := segmentHeaderSize + int(cut)%(len(data)-segmentHeaderSize+1)
		// want is the number of entries in the frames that end at the cut
		// or before it.
		end, want := segmentHeaderSize, 0
		for _, g := range groups {
			size := frameHeaderSize
			for _, e := range g {
				size += entryHeaderSize + len(e)
			}
			if end+size > at {
				break
			}
			end += size
			want += len(g)
		}
		s, err := scanSegment(data[:at], 1, true)
		if err != nil {
			t.Fatalf("scanSegment of the segment cut at %d of %d bytes: %v", at, len(data), err)
		}
		if s.end != int64(end) || s.last != statemachine.LSN(want) {
			t.Fatalf("scanSegment of the segment cut at %d kept the frames up to %d with the last LSN %d, want up to %d with LSN %d", at, s.end, s.last, end, want)
		}
		if s.torn != (at != end) {
			t.Fatalf("scanSegment of the segment cut at %d reported a torn tail: %v, want %v", at, s.torn, at != end)
		}
	})
}
