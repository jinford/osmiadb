package commitlog

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"runtime"
	"testing"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/journal"
)

func buildSegment(seq uint64, shards []shardRecord, groups ...[]frameEntry) []byte {
	data := encodeSegmentHeader(seq, shards)
	for _, g := range groups {
		if len(g) == 0 {
			continue
		}
		buf := make([]byte, frameHeaderSize)
		for _, e := range g {
			buf = appendEntry(buf, e.shardNum, e.lsn, e.data)
		}
		sealFrame(buf, len(g))
		data = append(data, buf...)
	}
	return data
}

func allocBound(n int) uint64 { return 8192 + 8*uint64(n) }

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

func FuzzDecodeSegment(f *testing.F) {
	shards := []shardRecord{
		{shardNum: 1, shardID: "meta", committed: 2, checkpointed: 1},
		{shardNum: 2, shardID: "shard_0", committed: 0, checkpointed: 0},
	}
	valid := buildSegment(5, shards, []frameEntry{
		{shardNum: 1, lsn: 3, data: []byte("a")},
		{shardNum: 2, lsn: 1, data: []byte("bc")},
	})
	f.Add(valid)
	f.Add(valid[:len(valid)-3])
	f.Add(append(bytes.Clone(valid), make([]byte, 40)...))
	f.Add(encodeSegmentHeader(5, shards))
	f.Add([]byte{})

	// A frame with valid checksums whose count exceeds what the payload can hold.
	badFrame := appendEntry(make([]byte, frameHeaderSize), 1, 3, nil)
	sealFrame(badFrame, 1<<20)
	f.Add(append(encodeSegmentHeader(5, shards), badFrame...))

	f.Fuzz(func(t *testing.T, data []byte) {
		var start int64
		var recs []shardRecord
		var err error
		checkAlloc(t, len(data), func() {
			start, recs, err = decodeSegmentHeader(data, 5)
		})
		if err != nil {
			return
		}
		if start < segmentHeaderSize || start > int64(len(data)) {
			t.Fatalf("decodeSegmentHeader returned invalid start offset %d for %d bytes", start, len(data))
		}
		reHeader := encodeSegmentHeader(5, recs)
		if int64(len(reHeader)) == start && !bytes.Equal(reHeader, data[:start]) {
			t.Fatalf("header did not round-trip identically")
		}
		off := start
		for off < int64(len(data)) {
			var h frameHeader
			var entries []frameEntry
			checkAlloc(t, len(data[off:]), func() {
				h, entries, err = decodeFrame(data[off:])
			})
			if err != nil {
				break
			}
			if h.ext == 0 {
				buf := make([]byte, frameHeaderSize)
				for _, e := range entries {
					buf = appendEntry(buf, e.shardNum, e.lsn, e.data)
				}
				sealFrame(buf, len(entries))
				if !bytes.Equal(buf, data[off:off+h.size()]) {
					t.Fatalf("frame did not round-trip identically")
				}
			}
			off += h.size()
		}
	})
}

func FuzzTornTail(f *testing.F) {
	f.Add([]byte("a\xfeb\xffcd"), uint16(50))
	f.Add([]byte("abc"), uint16(0))
	f.Add([]byte("\xff\xff\x00\x00\xfe"), uint16(70))
	f.Fuzz(func(t *testing.T, input []byte, cut uint16) {
		shards := []shardRecord{{shardNum: 1, shardID: "shard_0"}}
		var groups [][]frameEntry
		var lsn logentry.LSN = 1
		for g := range bytes.SplitSeq(input, []byte{0xff}) {
			var frame []frameEntry
			for e := range bytes.SplitSeq(g, []byte{0xfe}) {
				frame = append(frame, frameEntry{shardNum: 1, lsn: lsn, data: e})
				lsn++
			}
			groups = append(groups, frame)
		}
		data := buildSegment(1, shards, groups...)
		hdrLen := len(encodeSegmentHeader(1, shards))
		if len(data) == hdrLen {
			return
		}
		at := hdrLen + int(cut)%(len(data)-hdrLen+1)
		off := int64(hdrLen)
		var kept []frameEntry
		for off < int64(at) {
			h, entries, err := decodeFrame(data[off:at])
			if err != nil {
				if !tornTail(data[off:at], off) {
					t.Fatalf("cut at %d of %d bytes was not recognized as tornTail (off=%d)", at, len(data), off)
				}
				break
			}
			kept = append(kept, entries...)
			off += h.size()
		}
		if off == int64(at) && len(kept) == 0 && at > hdrLen {
			t.Fatalf("cut at %d kept no entries without error", at)
		}
	})
}

func TestFrameEntries(t *testing.T) {
	frame := make([]byte, frameHeaderSize)
	frame = appendEntry(frame, 1, 7, []byte("a"))
	frame = appendEntry(frame, 2, 1, nil)
	frame = appendEntry(frame, 1, 8, []byte("bc"))
	sealFrame(frame, 3)

	if count, err := FrameEntries(frame); err != nil || count != 3 {
		t.Errorf("FrameEntries = %d, %v, want 3, nil", count, err)
	}
	if _, err := FrameEntries(frame[:frameHeaderSize-1]); err == nil {
		t.Error("FrameEntries of short header returned nil error")
	}
	changed := bytes.Clone(frame)
	changed[8] ^= 1
	if _, err := FrameEntries(changed); err == nil {
		t.Error("FrameEntries of corrupted header returned nil error")
	}
}

func TestFrameFirstLSN(t *testing.T) {
	single := make([]byte, frameHeaderSize)
	single = appendEntry(single, 1, 1, []byte("a"))
	sealFrame(single, 1)
	if first, count, err := FrameFirstLSN(single); err != nil || first != 1 || count != 1 {
		t.Errorf("FrameFirstLSN(single) = %d, %d, %v, want 1, 1, nil", first, count, err)
	}

	multi := make([]byte, frameHeaderSize)
	multi = appendEntry(multi, 1, 7, []byte("a"))
	multi = appendEntry(multi, 2, 1, nil)
	multi = appendEntry(multi, 1, 8, []byte("bc"))
	sealFrame(multi, 3)
	if first, count, err := FrameFirstLSN(multi); err != nil || first != 7 || count != 3 {
		t.Errorf("FrameFirstLSN(multi) = %d, %d, %v, want 7, 3, nil", first, count, err)
	}

	if _, _, err := FrameFirstLSN(multi[:frameHeaderSize+entryHeaderSize-1]); err == nil {
		t.Error("FrameFirstLSN of truncated first entry returned nil error")
	}
	changed := bytes.Clone(multi)
	changed[8] ^= 1
	if _, _, err := FrameFirstLSN(changed); err == nil {
		t.Error("FrameFirstLSN of corrupted header returned nil error")
	}
}

func TestSegmentHeaderValidation(t *testing.T) {
	shards := []shardRecord{
		{shardNum: 2, shardID: "shard_0", committed: 4, checkpointed: 2},
		{shardNum: 1, shardID: "meta", committed: 10, checkpointed: 5},
	}
	hdr := encodeSegmentHeader(3, shards)
	end, recs, err := decodeSegmentHeader(hdr, 3)
	if err != nil {
		t.Fatalf("decodeSegmentHeader: %v", err)
	}
	if int(end) != len(hdr) {
		t.Fatalf("end = %d, want %d", end, len(hdr))
	}
	if len(recs) != 2 || recs[0].shardNum != 1 || recs[1].shardNum != 2 {
		t.Fatalf("decoded shard records not sorted by shardNum: %+v", recs)
	}
	if _, _, err := decodeSegmentHeader(hdr, 4); err == nil {
		t.Fatal("expected mismatch on seq")
	}
	// Duplicate shard ID in crafted header extension must fail.
	bad := make([]byte, segmentHeaderSize+4+2*(4+4+1+16))
	copy(bad, segmentMagic[:])
	binary.LittleEndian.PutUint64(bad[8:], formatVersion)
	binary.LittleEndian.PutUint64(bad[16:], 1)
	binary.LittleEndian.PutUint32(bad[24:], uint32(len(bad)-segmentHeaderSize))
	ext := bad[segmentHeaderSize:]
	binary.LittleEndian.PutUint32(ext[0:], 2)
	off := 4
	for i := uint32(1); i <= 2; i++ {
		binary.LittleEndian.PutUint32(ext[off:], i)
		binary.LittleEndian.PutUint32(ext[off+4:], 1)
		ext[off+8] = 'a'
		off += 9 + 16
	}
	binary.LittleEndian.PutUint32(bad[28:], checksum(bad[:28], ext))
	if _, _, err := decodeSegmentHeader(bad, 1); err == nil || errors.Is(err, journal.ErrClosed) {
		t.Fatalf("expected error on duplicate shard ID, got %v", err)
	}
}
