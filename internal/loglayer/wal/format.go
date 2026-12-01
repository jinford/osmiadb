package wal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"strconv"
	"strings"

	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/version"
)

// The files of a WAL directory are:
//
//   - LOCK, which an open Log locks,
//   - the segments, each named by the LSN of its first entry in 20 digits,
//     such as 00000000000000000001.wal,
//   - snapshot, which holds the snapshot that the Log keeps.
//
// The Log writes a segment or the snapshot to a name that ends in .tmp, syncs
// it, and then renames it. So a segment or a snapshot under its own name is
// always whole. Open removes the files whose names end in .tmp.
//
// All numbers are little endian. Each header has the size of an extension:
// bytes that another build can add, and that this build skips. A checksum
// covers the extension.
const (
	lockName      = "LOCK"
	snapshotName  = "snapshot"
	segmentSuffix = ".wal"
	tmpSuffix     = ".tmp"
	// lsnDigits is the number of digits of the LSN in the name of a segment.
	lsnDigits = 20
)

// formatVersion is the format version that this build writes, and the only
// one that it reads.
var formatVersion = version.FormatVersion()

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// checksum returns the CRC32C of the parts, one after the other.
func checksum(parts ...[]byte) uint32 {
	var c uint32
	for _, p := range parts {
		c = crc32.Update(c, castagnoli, p)
	}
	return c
}

// segmentName returns the name of the segment whose first entry has the LSN
// first.
func segmentName(first statemachine.LSN) string {
	return fmt.Sprintf("%0*d%s", lsnDigits, uint64(first), segmentSuffix)
}

// parseSegmentName returns the LSN in the name of a segment. It reports false
// when name is not the name of a segment.
func parseSegmentName(name string) (statemachine.LSN, bool) {
	digits, ok := strings.CutSuffix(name, segmentSuffix)
	if !ok || len(digits) != lsnDigits {
		return 0, false
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	return statemachine.LSN(n), true
}

// A segment starts with this header:
//
//	0   8 bytes  segmentMagic
//	8   uint64   format version
//	16  uint64   LSN of the first entry of the segment
//	24  uint32   size of the extension
//	28  uint32   CRC32C of the bytes 0 to 28 and of the extension
//	32           the extension
//
// The frames follow the header.
const segmentHeaderSize = 32

var segmentMagic = [8]byte{'O', 'S', 'M', 'I', 'A', 'W', 'A', 'L'}

// encodeSegmentHeader returns the header of a segment whose first entry has
// the LSN first.
func encodeSegmentHeader(first statemachine.LSN) []byte {
	b := make([]byte, segmentHeaderSize)
	copy(b, segmentMagic[:])
	binary.LittleEndian.PutUint64(b[8:], formatVersion)
	binary.LittleEndian.PutUint64(b[16:], uint64(first))
	binary.LittleEndian.PutUint32(b[24:], 0)
	binary.LittleEndian.PutUint32(b[28:], checksum(b[:28]))
	return b
}

// errFormatVersion is the error of a file of another format version.
type errFormatVersion struct {
	file    string
	version uint64
}

func (e *errFormatVersion) Error() string {
	return fmt.Sprintf("%s has the format version %d, and this build reads only the format version %d", e.file, e.version, formatVersion)
}

// decodeSegmentHeader checks the header at the start of the data of a
// segment, and returns the size of the header with its extension. first is
// the LSN in the name of the segment.
func decodeSegmentHeader(data []byte, first statemachine.LSN) (int64, error) {
	if len(data) < segmentHeaderSize {
		return 0, fmt.Errorf("the segment has %d bytes, fewer than the %d bytes of its header", len(data), segmentHeaderSize)
	}
	if !bytes.Equal(data[:8], segmentMagic[:]) {
		return 0, errors.New("the segment does not start with the magic bytes of a WAL segment")
	}
	ext := int64(binary.LittleEndian.Uint32(data[24:]))
	if int64(len(data)) < segmentHeaderSize+ext {
		return 0, fmt.Errorf("the header of the segment has an extension of %d bytes, and the segment ends before it", ext)
	}
	size := segmentHeaderSize + ext
	if got := checksum(data[:28], data[segmentHeaderSize:size]); got != binary.LittleEndian.Uint32(data[28:]) {
		return 0, errors.New("the checksum of the segment header does not match")
	}
	if v := binary.LittleEndian.Uint64(data[8:]); v != formatVersion {
		return 0, &errFormatVersion{file: "the segment", version: v}
	}
	if got := statemachine.LSN(binary.LittleEndian.Uint64(data[16:])); got != first {
		return 0, fmt.Errorf("the header of the segment says that its first LSN is %d, and its name says %d", got, first)
	}
	return size, nil
}

// A frame holds the entries of one group. The Log writes it with one write:
//
//	0   uint32   size of the extension
//	4   uint32   size of the payload
//	8   uint64   LSN of the first entry of the frame
//	16  uint32   number of entries
//	20  uint32   CRC32C of the extension and of the payload
//	24  uint32   CRC32C of the bytes 0 to 24
//	28           the extension, and then the payload
//
// The payload holds each entry as a uint32 size and the bytes of the entry.
const (
	frameHeaderSize = 28
	// entryHeaderSize is the size of the size of an entry in the payload.
	entryHeaderSize = 4
)

// frameHeader is the fixed part of the header of a frame.
type frameHeader struct {
	ext     uint32
	payload uint32
	first   statemachine.LSN
	count   uint32
	dataCRC uint32
}

// size returns the size of the whole frame.
func (h frameHeader) size() int64 {
	return frameHeaderSize + int64(h.ext) + int64(h.payload)
}

// last returns the LSN of the last entry of the frame.
func (h frameHeader) last() statemachine.LSN {
	return h.first + statemachine.LSN(h.count) - 1
}

// decodeFrameHeader decodes the fixed part of the header at the start of b.
func decodeFrameHeader(b []byte) (frameHeader, error) {
	if len(b) < frameHeaderSize {
		return frameHeader{}, fmt.Errorf("%d bytes remain, fewer than the %d bytes of a frame header", len(b), frameHeaderSize)
	}
	if checksum(b[:24]) != binary.LittleEndian.Uint32(b[24:]) {
		return frameHeader{}, errors.New("the checksum of the frame header does not match")
	}
	h := frameHeader{
		ext:     binary.LittleEndian.Uint32(b[0:]),
		payload: binary.LittleEndian.Uint32(b[4:]),
		first:   statemachine.LSN(binary.LittleEndian.Uint64(b[8:])),
		count:   binary.LittleEndian.Uint32(b[16:]),
		dataCRC: binary.LittleEndian.Uint32(b[20:]),
	}
	if h.count == 0 {
		return frameHeader{}, errors.New("the frame has no entry")
	}
	if h.first == 0 {
		return frameHeader{}, errors.New("the frame starts at LSN 0")
	}
	return h, nil
}

// FrameEntries returns the LSN of the first entry of the frame at the start
// of b, and the number of the entries of the frame. It reads only the fixed
// part of the header of the frame, and fails when that part is not whole or
// its checksum does not match. A tool that sees the write of a frame learns
// from it how many entries one sync makes durable.
func FrameEntries(b []byte) (first statemachine.LSN, count int, err error) {
	h, err := decodeFrameHeader(b)
	if err != nil {
		return 0, 0, err
	}
	return h.first, int(h.count), nil
}

// decodeFrame decodes the frame at the start of b, checks both checksums, and
// returns the header and the entries. The entries share the memory of b.
func decodeFrame(b []byte) (frameHeader, [][]byte, error) {
	h, err := decodeFrameHeader(b)
	if err != nil {
		return frameHeader{}, nil, err
	}
	size := h.size()
	if int64(len(b)) < size {
		return frameHeader{}, nil, fmt.Errorf("the frame has %d bytes, and %d bytes remain", size, len(b))
	}
	body := b[frameHeaderSize:size]
	if checksum(body) != h.dataCRC {
		return frameHeader{}, nil, errors.New("the checksum of the frame payload does not match")
	}
	payload := body[h.ext:]
	// Each entry has at least the bytes of its size. The check comes before
	// the allocation of the entries, so that a count in damaged bytes cannot
	// take all the memory.
	if uint64(h.count) > uint64(len(payload))/entryHeaderSize {
		return frameHeader{}, nil, fmt.Errorf("the frame has %d entries, and its payload of %d bytes holds at most %d", h.count, len(payload), len(payload)/entryHeaderSize)
	}
	entries := make([][]byte, 0, h.count)
	for i := range h.count {
		if len(payload) < entryHeaderSize {
			return frameHeader{}, nil, fmt.Errorf("the payload ends in the size of entry %d of %d", i+1, h.count)
		}
		n := binary.LittleEndian.Uint32(payload)
		payload = payload[entryHeaderSize:]
		if uint64(len(payload)) < uint64(n) {
			return frameHeader{}, nil, fmt.Errorf("entry %d of %d has %d bytes, and %d bytes of the payload remain", i+1, h.count, n, len(payload))
		}
		entries = append(entries, payload[:n:n])
		payload = payload[n:]
	}
	if len(payload) != 0 {
		return frameHeader{}, nil, fmt.Errorf("the payload has %d bytes after its %d entries", len(payload), h.count)
	}
	return h, entries, nil
}

// appendEntry appends an entry to the payload of a frame.
func appendEntry(buf, data []byte) []byte {
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(data)))
	return append(buf, data...)
}

// sealFrame fills the header of the frame in buf. buf starts with
// frameHeaderSize bytes for the header, and the payload follows them.
func sealFrame(buf []byte, first statemachine.LSN, count int) {
	payload := buf[frameHeaderSize:]
	binary.LittleEndian.PutUint32(buf[0:], 0)
	binary.LittleEndian.PutUint32(buf[4:], uint32(len(payload)))
	binary.LittleEndian.PutUint64(buf[8:], uint64(first))
	binary.LittleEndian.PutUint32(buf[16:], uint32(count))
	binary.LittleEndian.PutUint32(buf[20:], checksum(payload))
	binary.LittleEndian.PutUint32(buf[24:], checksum(buf[:24]))
}

// scanned is what scanSegment found in a segment.
type scanned struct {
	// start is the offset of the first frame.
	start int64
	// end is the end of the last whole frame.
	end int64
	// last is the LSN of the last entry, or the first LSN minus 1 when the
	// segment has no frame.
	last statemachine.LSN
	// torn reports that bytes after end are the torn tail of a crash.
	torn bool
}

// scanSegment checks the data of the segment whose name has the LSN first.
// Each frame must be whole, and must start at the LSN after the frame before
// it. isLast reports that the segment is the last one. Only the last segment
// can end in a torn tail. Any other data that fails a check is corrupted.
func scanSegment(data []byte, first statemachine.LSN, isLast bool) (scanned, error) {
	start, err := decodeSegmentHeader(data, first)
	if err != nil {
		var ev *errFormatVersion
		if errors.As(err, &ev) {
			return scanned{}, err
		}
		return scanned{}, corrupted(err)
	}
	off, next := start, first
	for off < int64(len(data)) {
		h, _, err := decodeFrame(data[off:])
		if err == nil && h.first != next {
			return scanned{}, corrupted(fmt.Errorf("the frame at offset %d starts at LSN %d, and the frame before it ends at LSN %d", off, h.first, next-1))
		}
		if err != nil {
			if isLast && tornTail(data[off:], off) {
				return scanned{start: start, end: off, last: next - 1, torn: true}, nil
			}
			return scanned{}, corrupted(fmt.Errorf("the frame at offset %d: %w", off, err))
		}
		off += h.size()
		next = h.last() + 1
	}
	if !isLast && next == first {
		return scanned{}, corrupted(errors.New("the segment has no frame, and a segment after it exists"))
	}
	return scanned{start: start, end: off, last: next - 1}, nil
}

// sectorSize is the unit that a disk writes whole. A file system can lose a
// sector that a crash stopped, and it then reads the sector as zeros.
const sectorSize = 512

// tornTail reports whether rest, from the frame at offset off that failed its
// checks to the end of the last segment, is the tail of a write that a crash
// stopped.
//
// The Log writes a frame with one write, and writes the next frame only after
// the sync of this one. So only the last frame of the last segment can be
// written in part, and a frame that another write follows is corrupted. A
// crash can keep the first part of the write and lose the rest. The file
// system can then end the file early, or read the part that it lost as
// zeros.
func tornTail(rest []byte, off int64) bool {
	written := len(bytes.TrimRight(rest, "\x00"))
	if written < frameHeaderSize {
		// The write stopped in the header, or wrote nothing.
		return true
	}
	h, err := decodeFrameHeader(rest)
	if err != nil {
		// A whole header is wrong. A crash leaves the part it lost as zeros,
		// so the header was written, and then changed.
		return false
	}
	size := h.size()
	switch {
	case size > int64(len(rest)):
		// The file ends in the frame.
		return true
	case size < int64(len(rest)):
		// Another write follows the frame.
		return false
	}
	if checksum(rest[frameHeaderSize:size]) == h.dataCRC {
		// The frame is whole, and something else is wrong with it.
		return false
	}
	return hasLostSector(rest, off)
}

// hasLostSector reports whether the frame at offset off has a sector that
// reads as zeros: a whole sector after the first, or the part of the last
// sector up to the end of the frame. The first sector holds the header, which
// was written.
func hasLostSector(frame []byte, off int64) bool {
	end := off + int64(len(frame))
	for s := (off/sectorSize + 1) * sectorSize; s < end; s += sectorSize {
		part := frame[s-off : min(s+sectorSize, end)-off]
		if len(bytes.TrimLeft(part, "\x00")) == 0 {
			return true
		}
	}
	return false
}

// A snapshot file has this header:
//
//	0   8 bytes  snapshotMagic
//	8   uint64   format version
//	16  uint64   LSN of the snapshot
//	24  uint64   size of the data
//	32  uint32   size of the extension
//	36  uint32   CRC32C of the extension and of the data
//	40  uint32   CRC32C of the bytes 0 to 40
//	44           the extension, and then the data
const snapshotHeaderSize = 44

var snapshotMagic = [8]byte{'O', 'S', 'M', 'I', 'A', 'S', 'N', 'P'}

// encodeSnapshotHeader returns the header of the snapshot file of s.
func encodeSnapshotHeader(s statemachine.Snapshot) []byte {
	b := make([]byte, snapshotHeaderSize)
	copy(b, snapshotMagic[:])
	binary.LittleEndian.PutUint64(b[8:], formatVersion)
	binary.LittleEndian.PutUint64(b[16:], uint64(s.LSN))
	binary.LittleEndian.PutUint64(b[24:], uint64(len(s.Data)))
	binary.LittleEndian.PutUint32(b[32:], 0)
	binary.LittleEndian.PutUint32(b[36:], checksum(s.Data))
	binary.LittleEndian.PutUint32(b[40:], checksum(b[:40]))
	return b
}

// decodeSnapshot checks the data of a snapshot file, and returns the
// snapshot. The data of the snapshot shares the memory of data.
func decodeSnapshot(data []byte) (statemachine.Snapshot, error) {
	if len(data) < snapshotHeaderSize {
		return statemachine.Snapshot{}, corrupted(fmt.Errorf("the snapshot file has %d bytes, fewer than the %d bytes of its header", len(data), snapshotHeaderSize))
	}
	if !bytes.Equal(data[:8], snapshotMagic[:]) {
		return statemachine.Snapshot{}, corrupted(errors.New("the snapshot file does not start with the magic bytes of a snapshot"))
	}
	if checksum(data[:40]) != binary.LittleEndian.Uint32(data[40:]) {
		return statemachine.Snapshot{}, corrupted(errors.New("the checksum of the snapshot header does not match"))
	}
	if v := binary.LittleEndian.Uint64(data[8:]); v != formatVersion {
		return statemachine.Snapshot{}, &errFormatVersion{file: "the snapshot file", version: v}
	}
	lsn := statemachine.LSN(binary.LittleEndian.Uint64(data[16:]))
	size := binary.LittleEndian.Uint64(data[24:])
	ext := uint64(binary.LittleEndian.Uint32(data[32:]))
	if uint64(len(data)-snapshotHeaderSize) != ext+size {
		return statemachine.Snapshot{}, corrupted(fmt.Errorf("the snapshot file has %d bytes after its header, and its header says %d", len(data)-snapshotHeaderSize, ext+size))
	}
	body := data[snapshotHeaderSize:]
	if checksum(body) != binary.LittleEndian.Uint32(data[36:]) {
		return statemachine.Snapshot{}, corrupted(errors.New("the checksum of the snapshot data does not match"))
	}
	if lsn == 0 {
		return statemachine.Snapshot{}, corrupted(errors.New("the snapshot is at LSN 0"))
	}
	return statemachine.Snapshot{LSN: lsn, Data: body[ext:]}, nil
}
