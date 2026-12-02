package valuefile

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

var le = binary.LittleEndian

// FormatVersion is the format version that this build writes and reads.
const FormatVersion = 1

// TailSize is the size of the tail of a value file.
const TailSize = 40

// The states of an ordinal in the table.
const (
	statePresent byte = 1
	stateAbsent  byte = 2
)

// tail is the decoded tail of a value file.
type tail struct {
	tableOffset   uint64
	tableSize     uint64
	tableChecksum uint32
	propsOffset   uint64
	propsSize     uint32
	propsChecksum uint32
	version       uint32
}

func (t tail) append(dst []byte) []byte {
	dst = le.AppendUint64(dst, t.tableOffset)
	dst = le.AppendUint64(dst, t.tableSize)
	dst = le.AppendUint32(dst, t.tableChecksum)
	dst = le.AppendUint64(dst, t.propsOffset)
	dst = le.AppendUint32(dst, t.propsSize)
	dst = le.AppendUint32(dst, t.propsChecksum)
	return le.AppendUint32(dst, t.version)
}

// decodeTail decodes the tail b of a file of fileSize bytes, and checks that
// the parts that it places fill the file after the records.
func decodeTail(b []byte, fileSize uint64) (tail, error) {
	if len(b) != TailSize {
		return tail{}, corrupted("the tail of a value file has %d bytes, want %d", len(b), TailSize)
	}
	t := tail{
		tableOffset:   le.Uint64(b[0:]),
		tableSize:     le.Uint64(b[8:]),
		tableChecksum: le.Uint32(b[16:]),
		propsOffset:   le.Uint64(b[20:]),
		propsSize:     le.Uint32(b[28:]),
		propsChecksum: le.Uint32(b[32:]),
		version:       le.Uint32(b[36:]),
	}
	if t.version != FormatVersion {
		return tail{}, corrupted("a value file has the format version %d, and this build reads only the version %d", t.version, FormatVersion)
	}
	if fileSize < TailSize {
		return tail{}, corrupted("a value file of %d bytes is shorter than its tail of %d bytes", fileSize, TailSize)
	}
	propsEnd := fileSize - TailSize
	if uint64(t.propsSize) > propsEnd || t.propsOffset != propsEnd-uint64(t.propsSize) {
		return tail{}, corrupted("the tail of a value file of %d bytes places the properties of %d bytes at the offset %d, and they do not end at the tail", fileSize, t.propsSize, t.propsOffset)
	}
	if t.tableSize > t.propsOffset || t.tableOffset != t.propsOffset-t.tableSize {
		return tail{}, corrupted("the tail of a value file places the table of %d bytes at the offset %d, and it does not end at the properties at the offset %d", t.tableSize, t.tableOffset, t.propsOffset)
	}
	return t, nil
}

// properties are the decoded properties of a value file.
type properties struct {
	id         base.ValueFileID
	generation uint64
	chunkSize  uint32
	ext        []byte
}

// propsFixedSize is the size of the properties before the extension.
const propsFixedSize = 24

func (p properties) append(dst []byte) []byte {
	dst = le.AppendUint64(dst, uint64(p.id))
	dst = le.AppendUint64(dst, p.generation)
	dst = le.AppendUint32(dst, p.chunkSize)
	dst = le.AppendUint32(dst, uint32(len(p.ext)))
	return append(dst, p.ext...)
}

// decodeProperties decodes the properties b. The extension points into b.
func decodeProperties(b []byte) (properties, error) {
	if len(b) < propsFixedSize {
		return properties{}, corrupted("the properties of a value file have %d bytes, fewer than %d", len(b), propsFixedSize)
	}
	p := properties{
		id:         base.ValueFileID(le.Uint64(b[0:])),
		generation: le.Uint64(b[8:]),
		chunkSize:  le.Uint32(b[16:]),
	}
	if p.chunkSize == 0 {
		return properties{}, corrupted("the properties of a value file have the chunk size 0")
	}
	if e := le.Uint32(b[20:]); uint64(e) != uint64(len(b)-propsFixedSize) {
		return properties{}, corrupted("the properties of a value file of %d bytes have an extension of %d bytes, want %d", len(b), e, len(b)-propsFixedSize)
	}
	p.ext = b[propsFixedSize:]
	return p, nil
}

// chunkCount returns the number of chunks of a value of size bytes.
func chunkCount(size uint64, chunkSize uint32) uint64 {
	c := uint64(chunkSize)
	return size/c + min(size%c, 1)
}

// recordSize returns the size of the record of a value of size bytes, and
// false when it does not fit in a uint64.
func recordSize(size uint64, chunkSize uint32) (uint64, bool) {
	n := chunkCount(size, chunkSize)
	if n > math.MaxUint64/4 || size > math.MaxUint64-4*n {
		return 0, false
	}
	return 4*n + size, true
}

// entry is the entry of one ordinal in the table.
type entry struct {
	present  bool
	offset   uint64
	size     uint64
	checksum uint32
	key      []byte
}

// table is a decoded table. It points into the bytes that it decodes from.
type table struct {
	n      uint32
	ext    []byte
	states []byte
	fixed  []byte // the offsets, the sizes, the checksums, and the key ends
	keys   []byte
	// end is the offset where the last record ends.
	end uint64
}

// tableEntrySize is the size of the fixed fields of one ordinal.
const tableEntrySize = 1 + 8 + 8 + 4 + 4

// tableHeadSize is the size of the table before the extension.
const tableHeadSize = 8

func (t *table) len() int { return int(t.n) }

func (t *table) offset(i int) uint64 { return le.Uint64(t.fixed[8*i:]) }
func (t *table) size(i int) uint64   { return le.Uint64(t.fixed[8*int(t.n)+8*i:]) }
func (t *table) checksum(i int) uint32 {
	return le.Uint32(t.fixed[16*int(t.n)+4*i:])
}
func (t *table) keyEnd(i int) uint32 {
	if i < 0 {
		return 0
	}
	return le.Uint32(t.fixed[20*int(t.n)+4*i:])
}

// entry returns the entry of the ordinal i, which is below t.len().
func (t *table) entry(i int) entry {
	if t.states[i] != statePresent {
		return entry{}
	}
	return entry{
		present:  true,
		offset:   t.offset(i),
		size:     t.size(i),
		checksum: t.checksum(i),
		key:      t.keys[t.keyEnd(i-1):t.keyEnd(i):t.keyEnd(i)],
	}
}

// decodeTable decodes the table b of a file whose chunk size is chunkSize.
// The table points into b.
func decodeTable(b []byte, chunkSize uint32) (table, error) {
	if len(b) < tableHeadSize {
		return table{}, corrupted("the table of a value file has %d bytes, fewer than %d", len(b), tableHeadSize)
	}
	n := le.Uint32(b[0:])
	e := le.Uint32(b[4:])
	rest := uint64(len(b) - tableHeadSize)
	if uint64(e) > rest {
		return table{}, corrupted("the table of a value file has an extension of %d bytes, and only %d bytes follow", e, rest)
	}
	rest -= uint64(e)
	if uint64(n)*tableEntrySize > rest {
		return table{}, corrupted("the table of a value file has %d ordinals of %d bytes each, and only %d bytes follow", n, tableEntrySize, rest)
	}
	if n == 0 {
		return table{}, corrupted("the table of a value file has no ordinal")
	}
	at := uint64(tableHeadSize)
	t := table{n: n, ext: b[at : at+uint64(e)]}
	at += uint64(e)
	t.states = b[at : at+uint64(n)]
	at += uint64(n)
	t.fixed = b[at : at+uint64(n)*(tableEntrySize-1)]
	at += uint64(n) * (tableEntrySize - 1)
	t.keys = b[at:]
	var end uint64
	var keyEnd uint32
	present := 0
	for i := range int(n) {
		ke := t.keyEnd(i)
		if ke < keyEnd || uint64(ke) > uint64(len(t.keys)) {
			return table{}, corrupted("the key of the ordinal %d in a value file ends at %d, out of the %d bytes of the keys after %d", i, ke, len(t.keys), keyEnd)
		}
		switch t.states[i] {
		case statePresent:
			present++
			if off := t.offset(i); off != end {
				return table{}, corrupted("the record of the ordinal %d in a value file is at the offset %d, want %d", i, off, end)
			}
			rs, ok := recordSize(t.size(i), chunkSize)
			if !ok || rs > math.MaxUint64-end {
				return table{}, corrupted("the value of the ordinal %d in a value file has the size %d, too large for a file", i, t.size(i))
			}
			end += rs
		case stateAbsent:
			if t.offset(i) != 0 || t.size(i) != 0 || t.checksum(i) != 0 || ke != keyEnd {
				return table{}, corrupted("the absent ordinal %d in a value file has a field that is not 0", i)
			}
		default:
			return table{}, corrupted("the ordinal %d in a value file has the state %d, want %d or %d", i, t.states[i], statePresent, stateAbsent)
		}
		keyEnd = ke
	}
	if uint64(keyEnd) != uint64(len(t.keys)) {
		return table{}, corrupted("the keys of a value file end at %d, and the table has %d bytes of keys", keyEnd, len(t.keys))
	}
	if present == 0 {
		return table{}, corrupted("the table of a value file has %d ordinals and none is present", n)
	}
	t.end = end
	return t, nil
}

// tableBuilder builds the body of a table, one ordinal after another.
type tableBuilder struct {
	ext       []byte
	states    []byte
	offsets   []uint64
	sizes     []uint64
	checksums []uint32
	keyEnds   []uint32
	keys      []byte
}

func (b *tableBuilder) len() int { return len(b.states) }

func (b *tableBuilder) addPresent(offset, size uint64, checksum uint32, key []byte) {
	b.states = append(b.states, statePresent)
	b.offsets = append(b.offsets, offset)
	b.sizes = append(b.sizes, size)
	b.checksums = append(b.checksums, checksum)
	b.keys = append(b.keys, key...)
	b.keyEnds = append(b.keyEnds, uint32(len(b.keys)))
}

func (b *tableBuilder) addAbsent() {
	b.states = append(b.states, stateAbsent)
	b.offsets = append(b.offsets, 0)
	b.sizes = append(b.sizes, 0)
	b.checksums = append(b.checksums, 0)
	b.keyEnds = append(b.keyEnds, uint32(len(b.keys)))
}

func (b *tableBuilder) append(dst []byte) []byte {
	dst = le.AppendUint32(dst, uint32(len(b.states)))
	dst = le.AppendUint32(dst, uint32(len(b.ext)))
	dst = append(dst, b.ext...)
	dst = append(dst, b.states...)
	for _, v := range b.offsets {
		dst = le.AppendUint64(dst, v)
	}
	for _, v := range b.sizes {
		dst = le.AppendUint64(dst, v)
	}
	for _, v := range b.checksums {
		dst = le.AppendUint32(dst, v)
	}
	for _, v := range b.keyEnds {
		dst = le.AppendUint32(dst, v)
	}
	return append(dst, b.keys...)
}

// corrupted returns an error with the mark of corrupted data.
func corrupted(format string, args ...any) error {
	return diskerr.Corrupted(fmt.Errorf(format, args...))
}
