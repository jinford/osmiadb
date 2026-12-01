package wal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"runtime"
	"testing"

	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/statemachine"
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

// allocBound is the most bytes that a decoder may allocate for an input of n
// bytes: a fixed part, and a part for each byte of the input. A decoder that
// allocates by a length in the input could otherwise take all the memory
// from a few damaged bytes.
func allocBound(n int) uint64 { return 4096 + 8*uint64(n) }

// checkAlloc runs decode, and fails the test when it allocates more than
// allocBound for an input of n bytes. The count of the runtime is of the
// whole process, and the fuzzing engine allocates in goroutines of its own.
// So checkAlloc runs decode three times, and takes the smallest count.
func checkAlloc(t *testing.T, n int, decode func()) {
	t.Helper()
	got := uint64(math.MaxUint64)
	for range 3 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		decode()
		runtime.ReadMemStats(&after)
		got = min(got, after.TotalAlloc-before.TotalAlloc)
	}
	if got > allocBound(n) {
		t.Fatalf("the decoder allocated %d bytes for an input of %d bytes, more than the bound of %d", got, n, allocBound(n))
	}
}

// reencodeSegment encodes again what scanSegment accepted in data: the
// header, and each whole frame. It reports false when the header or a frame
// has an extension, which this build reads and does not write.
func reencodeSegment(t *testing.T, data []byte, s scanned, first statemachine.LSN) ([]byte, bool) {
	t.Helper()
	if s.start != segmentHeaderSize {
		return nil, false
	}
	out := encodeSegmentHeader(first)
	for off := s.start; off < s.end; {
		h, entries, err := decodeFrame(data[off:])
		if err != nil {
			t.Fatalf("decode the frame at offset %d that scanSegment accepted: %v", off, err)
		}
		if h.ext != 0 {
			return nil, false
		}
		buf := make([]byte, frameHeaderSize)
		for _, e := range entries {
			buf = appendEntry(buf, e)
		}
		sealFrame(buf, h.first, len(entries))
		out = append(out, buf...)
		off += h.size()
	}
	return out, true
}

// FuzzScanSegment checks that scanSegment does not fail in other ways than
// with an error on any data, and that what it accepts is consistent. It also
// checks the two properties of a decoder: the bytes that it accepts encode
// again to the same bytes, and it allocates no more than allocBound.
func FuzzScanSegment(f *testing.F) {
	valid := buildSegment(5, [][]byte{[]byte("a")}, [][]byte{[]byte("bc"), nil, []byte("def")})
	f.Add(valid, true)
	f.Add(valid, false)
	f.Add(valid[:len(valid)-3], true)
	f.Add(append(bytes.Clone(valid), make([]byte, 40)...), true)
	f.Add(encodeSegmentHeader(5), false)
	f.Add([]byte{}, true)
	// A frame with good checksums whose count of entries is much more than
	// its payload can hold.
	frame := appendEntry(make([]byte, frameHeaderSize), nil)
	sealFrame(frame, 5, 1<<20)
	f.Add(append(encodeSegmentHeader(5), frame...), true)
	f.Fuzz(func(t *testing.T, data []byte, isLast bool) {
		var s scanned
		var err error
		checkAlloc(t, len(data), func() { s, err = scanSegment(data, 5, isLast) })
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
		if again, ok := reencodeSegment(t, data, s, 5); ok && !bytes.Equal(again, data[:s.end]) {
			t.Fatalf("the %d bytes that scanSegment accepted encode again to other bytes:\n% x\n% x", s.end, data[:s.end], again)
		}
	})
}

// FuzzDecodeSnapshot checks that decodeSnapshot does not fail in other ways
// than with an error on any data, that the bytes that it accepts encode again
// to the same bytes, and that it allocates no more than allocBound.
func FuzzDecodeSnapshot(f *testing.F) {
	snap := statemachine.Snapshot{LSN: 3, Data: []byte("state")}
	valid := append(encodeSnapshotHeader(snap), snap.Data...)
	f.Add(valid)
	f.Add(valid[:snapshotHeaderSize])
	f.Add(valid[:10])
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		var s statemachine.Snapshot
		var err error
		checkAlloc(t, len(data), func() { s, err = decodeSnapshot(data) })
		if err != nil {
			var ev *errFormatVersion
			if !errors.Is(err, loglayer.ErrDataCorrupted) && !errors.As(err, &ev) {
				t.Fatalf("decodeSnapshot = %v, want an error of corrupted data or of the format version", err)
			}
			return
		}
		// A snapshot with an extension has bytes that this build reads and
		// does not write.
		if binary.LittleEndian.Uint32(data[32:]) != 0 {
			return
		}
		if again := append(encodeSnapshotHeader(s), s.Data...); !bytes.Equal(again, data) {
			t.Fatalf("the %d bytes that decodeSnapshot accepted encode again to other bytes:\n% x\n% x", len(data), data, again)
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

// TestFrameEntriesReadsTheHeaderOfAFrame checks that FrameEntries returns the
// first LSN and the number of the entries of a frame, and fails on a header
// that is not whole or whose checksum does not match.
func TestFrameEntriesReadsTheHeaderOfAFrame(t *testing.T) {
	frame := make([]byte, frameHeaderSize)
	for _, e := range [][]byte{[]byte("a"), nil, []byte("bc")} {
		frame = appendEntry(frame, e)
	}
	sealFrame(frame, 7, 3)
	if first, count, err := FrameEntries(frame); err != nil || first != 7 || count != 3 {
		t.Errorf("FrameEntries = %d, %d, %v, want the first LSN 7 and 3 entries", first, count, err)
	}
	if _, _, err := FrameEntries(frame[:frameHeaderSize-1]); err == nil {
		t.Error("FrameEntries of a header that is not whole returned no error")
	}
	changed := bytes.Clone(frame)
	changed[16] ^= 1
	if _, _, err := FrameEntries(changed); err == nil {
		t.Error("FrameEntries of a header with a changed bit returned no error")
	}
}
