package datafile

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
)

// FormatVersion1 is the first format version of a data file. It is the only
// version that this build reads and writes.
const FormatVersion1 uint32 = 1

// TailSize is the size of the tail of a data file.
const TailSize = 76

// maxHeight is the most levels of the index that a reader accepts. Each
// level has at most half the blocks of the level below it, so a file with
// 2^40 data blocks has fewer levels.
const maxHeight = 40

// FilterMethod is the method of the filter of a data file.
type FilterMethod uint32

const (
	// NoFilter is a file with no filter.
	NoFilter FilterMethod = 0
	// FuseAndSuRF is a combined 8-bit Binary Fuse Filter and SuRF range filter.
	FuseAndSuRF FilterMethod = 1
)

// Tail is the tail of a data file.
type Tail struct {
	Root       block.Handle
	Filter     block.Handle
	Properties block.Handle
	// Extension is the place of the extension of the tail, which this build
	// does not read.
	Extension    block.Handle
	Height       uint32
	FilterMethod FilterMethod
	Version      uint32
}

// AppendTail appends the encoding of t to dst.
func AppendTail(dst []byte, t Tail) []byte {
	le := binary.LittleEndian
	for _, h := range []block.Handle{t.Root, t.Filter, t.Properties, t.Extension} {
		dst = le.AppendUint64(dst, h.Offset)
		dst = le.AppendUint32(dst, h.Size)
		dst = le.AppendUint32(dst, h.Checksum)
	}
	dst = le.AppendUint32(dst, t.Height)
	dst = le.AppendUint32(dst, uint32(t.FilterMethod))
	return le.AppendUint32(dst, t.Version)
}

// DecodeTail decodes a tail of TailSize bytes, and checks that its parts
// follow each other with no gap. It does not check the end of the parts
// against the size of the file; Open does.
func DecodeTail(b []byte) (Tail, error) {
	if len(b) != TailSize {
		return Tail{}, corrupted("the tail of a data file has %d bytes, want %d", len(b), TailSize)
	}
	le := binary.LittleEndian
	handle := func(off int) block.Handle {
		return block.Handle{Offset: le.Uint64(b[off:]), Size: le.Uint32(b[off+8:]), Checksum: le.Uint32(b[off+12:])}
	}
	t := Tail{
		Root:         handle(0),
		Filter:       handle(16),
		Properties:   handle(32),
		Extension:    handle(48),
		Height:       le.Uint32(b[64:]),
		FilterMethod: FilterMethod(le.Uint32(b[68:])),
		Version:      le.Uint32(b[72:]),
	}
	if t.Version != FormatVersion1 {
		return Tail{}, corrupted("a data file has the format version %d, and this build reads only the version %d", t.Version, FormatVersion1)
	}
	if t.Height == 0 || t.Height > maxHeight {
		return Tail{}, corrupted("the index of a data file has the height %d, which is not from 1 to %d", t.Height, maxHeight)
	}
	if t.Root.Size == 0 || t.Properties.Size == 0 {
		return Tail{}, corrupted("a data file has a root of %d bytes and properties of %d bytes, and neither can be empty", t.Root.Size, t.Properties.Size)
	}
	next := t.Properties.Offset
	switch t.FilterMethod {
	case NoFilter:
		if t.Filter != (block.Handle{}) {
			return Tail{}, corrupted("a data file with no filter has a filter of %d bytes at the offset %d", t.Filter.Size, t.Filter.Offset)
		}
	case FuseAndSuRF:
		if t.Filter.Size == 0 {
			return Tail{}, corrupted("a data file with a filter has a filter of 0 bytes")
		}
		next = t.Filter.Offset
	default:
		return Tail{}, corrupted("a data file has the filter method %d, which is not a method", uint32(t.FilterMethod))
	}
	if err := follows("root", t.Root, next); err != nil {
		return Tail{}, err
	}
	if t.FilterMethod != NoFilter {
		if err := follows("filter", t.Filter, t.Properties.Offset); err != nil {
			return Tail{}, err
		}
	}
	if err := follows("properties", t.Properties, t.Extension.Offset); err != nil {
		return Tail{}, err
	}
	if _, ok := end(t.Extension); !ok {
		return Tail{}, corrupted("the extension of the tail of a data file ends after the largest offset")
	}
	return t, nil
}

// end returns the offset after the last byte of the part at h. ok is false
// when it is after the largest offset of a file.
func end(h block.Handle) (uint64, bool) {
	e := h.Offset + uint64(h.Size)
	return e, h.Offset <= math.MaxInt64 && e <= math.MaxInt64
}

// follows checks that the part at h ends at next.
func follows(what string, h block.Handle, next uint64) error {
	if e, ok := end(h); !ok || e != next {
		return corrupted("the %s of a data file is %d bytes at the offset %d, and the next part starts at %d", what, h.Size, h.Offset, next)
	}
	return nil
}

// GroupBytes is the bytes of the large values of one group that the items
// of a file hold as values.
type GroupBytes struct {
	// Prefix is the prefix of the keys of the group.
	Prefix []byte
	// Bytes is the sum of the sizes of the large values.
	Bytes uint64
}

// Properties are the properties of a data file.
type Properties struct {
	// Version is the format version of the file.
	Version uint32
	// Items is the number of items.
	Items uint64
	// Deletes is the number of delete marks.
	Deletes uint64
	// ValueRefs is the number of value references.
	ValueRefs uint64
	// RawBytes is the sum of the raw bytes (base.Fixed.RawBytes) of the
	// items.
	RawBytes uint64
	// Generation is the generation of the manifest of the step that wrote the
	// file.
	Generation uint64
	// Number is the number of the file in that step.
	Number uint32
	// Smallest and Largest are the smallest and the largest key.
	Smallest, Largest []byte
	// Groups are the bytes of the large values that the items hold as values,
	// for each group, in the order of the prefixes. A group with none is not
	// there.
	Groups []GroupBytes
	// ext is the extension of the properties block, which this build skips.
	ext []byte
}

// propsHeaderSize is the size of the fixed part of the properties block.
const propsHeaderSize = 60

// AppendProperties appends the body of the properties block of p to dst.
// The version of p is in the tail, not in the block.
func AppendProperties(dst []byte, p Properties) []byte {
	le := binary.LittleEndian
	dst = le.AppendUint64(dst, p.Items)
	dst = le.AppendUint64(dst, p.Deletes)
	dst = le.AppendUint64(dst, p.ValueRefs)
	dst = le.AppendUint64(dst, p.RawBytes)
	dst = le.AppendUint64(dst, p.Generation)
	dst = le.AppendUint32(dst, p.Number)
	dst = le.AppendUint32(dst, uint32(len(p.Smallest)))
	dst = le.AppendUint32(dst, uint32(len(p.Largest)))
	dst = le.AppendUint32(dst, uint32(len(p.Groups)))
	dst = le.AppendUint32(dst, uint32(len(p.ext)))
	dst = append(dst, p.ext...)
	dst = append(dst, p.Smallest...)
	dst = append(dst, p.Largest...)
	for _, g := range p.Groups {
		dst = le.AppendUint32(dst, uint32(len(g.Prefix)))
		dst = append(dst, g.Prefix...)
		dst = le.AppendUint64(dst, g.Bytes)
	}
	return dst
}

// DecodeProperties decodes the body of a properties block of the format
// version. The keys and the prefixes point into body.
func DecodeProperties(body []byte, version uint32) (Properties, error) {
	r := reader{b: body}
	p := Properties{Version: version}
	p.Items, p.Deletes, p.ValueRefs, p.RawBytes, p.Generation = r.u64(), r.u64(), r.u64(), r.u64(), r.u64()
	p.Number = r.u32()
	a, b, g, e := r.u32(), r.u32(), r.u32(), r.u32()
	p.ext = r.take(uint64(e))
	p.Smallest = r.take(uint64(a))
	p.Largest = r.take(uint64(b))
	if r.err != nil {
		return Properties{}, fmt.Errorf("the properties of a data file: %w", r.err)
	}
	// Each group has 12 bytes at least, so the count is checked before the
	// slice of the groups is made.
	if uint64(g)*12 > uint64(len(body))-r.off {
		return Properties{}, corrupted("the properties of a data file have %d groups in %d bytes", g, uint64(len(body))-r.off)
	}
	if g > 0 {
		p.Groups = make([]GroupBytes, g)
	}
	for i := range p.Groups {
		p.Groups[i].Prefix = r.take(uint64(r.u32()))
		p.Groups[i].Bytes = r.u64()
		if r.err != nil {
			return Properties{}, fmt.Errorf("the group %d of the properties of a data file: %w", i, r.err)
		}
		if p.Groups[i].Bytes == 0 {
			return Properties{}, corrupted("the group %d of the properties of a data file has 0 bytes of large values", i)
		}
		if i > 0 && bytes.Compare(p.Groups[i-1].Prefix, p.Groups[i].Prefix) >= 0 {
			return Properties{}, corrupted("the group %d of the properties of a data file is not after the group before it", i)
		}
	}
	if r.off != uint64(len(body)) {
		return Properties{}, corrupted("the properties of a data file have %d bytes, and their parts end at %d", len(body), r.off)
	}
	switch {
	case p.Items == 0:
		return Properties{}, corrupted("the properties of a data file count no item")
	case p.Deletes > p.Items || p.ValueRefs > p.Items-p.Deletes:
		return Properties{}, corrupted("the properties of a data file count %d delete marks and %d value references in %d items", p.Deletes, p.ValueRefs, p.Items)
	case p.Items == 1 && !bytes.Equal(p.Smallest, p.Largest):
		return Properties{}, corrupted("the properties of a data file of one item have a smallest key that is not its largest key")
	case p.Items > 1 && bytes.Compare(p.Smallest, p.Largest) >= 0:
		return Properties{}, corrupted("the properties of a data file of %d items have a smallest key that is not before the largest key", p.Items)
	case p.RawBytes < keyBytes(p):
		return Properties{}, corrupted("the properties of a data file count %d raw bytes, fewer than the %d bytes of its smallest and largest keys", p.RawBytes, keyBytes(p))
	}
	return p, nil
}

// keyBytes returns the bytes of the smallest and the largest key of p, once
// when they are one key. The raw bytes of the items count each.
func keyBytes(p Properties) uint64 {
	if p.Items == 1 {
		return uint64(len(p.Smallest))
	}
	return uint64(len(p.Smallest)) + uint64(len(p.Largest))
}

// reader reads the fixed-width parts of a body in order.
type reader struct {
	b   []byte
	off uint64
	err error
}

func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (r *reader) u64() uint64 {
	if b := r.take(8); b != nil {
		return binary.LittleEndian.Uint64(b)
	}
	return 0
}

// take returns the next n bytes, or nil after the end of the body.
func (r *reader) take(n uint64) []byte {
	if r.err != nil {
		return nil
	}
	if n > uint64(len(r.b))-r.off {
		r.err = corrupted("%d bytes need %d bytes at the offset %d", len(r.b), n, r.off)
		return nil
	}
	b := r.b[r.off : r.off+n : r.off+n]
	r.off += n
	return b
}

// corrupted returns an error with the mark of corrupted data.
func corrupted(format string, args ...any) error {
	return diskerr.Corrupted(fmt.Errorf(format, args...))
}
