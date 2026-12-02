package datafile

import (
	"math/bits"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
)

// groupFieldsSize is the size of the fixed-width fields of one group in the
// properties: the length of its prefix and the bytes of its large values.
const groupFieldsSize = 4 + 8

// ItemOverhead returns the most bytes beyond its raw bytes that a data file
// of the Writer holds for one item, with the fixed values f: the fields of
// the item in its data block, its bits of the filter, a data block and its
// handle with a separator of freeSeparator bytes, an index block and its
// handle with such a separator, and the fields of a group. The package
// documentation derives it.
func ItemOverhead(f base.Fixed) int64 {
	dataBlock := int64(block.DataFixedSize + block.HandleFieldsSize + freeSeparator)
	indexBlock := int64(block.IndexFixedSize + block.HandleFieldsSize + freeSeparator)
	return block.ItemFieldsSize + (max(f.FilterBitsPerKey, 0)+7)/8 + dataBlock + indexBlock + groupFieldsSize
}

// filterFixedSize is the most bytes of a filter block beyond the bits of its
// keys: the compression method, the header, the 64 bits of the least
// filter, and the rounding of the bits to whole bytes.
const filterFixedSize = 1 + 8 + 8 + 1

// FileOverhead returns the most bytes beyond the bytes of its items that a
// data file of the Writer holds once, with the fixed values f: the tail, the
// properties with the smallest and the largest key, the part of the filter
// that does not grow with the keys, the separator of the last data block,
// and, at each level of the index, the last index block and its handle with
// the largest key. A key has at most base.MaxKeySize bytes. The package
// documentation derives it.
func FileOverhead(f base.Fixed) int64 {
	perLevel := int64(block.IndexFixedSize + block.HandleFieldsSize + base.MaxKeySize)
	return TailSize + 1 + propsHeaderSize + 2*base.MaxKeySize + filterFixedSize + base.MaxKeySize + int64(MaxHeight(f))*perLevel
}

// MaxHeight returns the most levels of the index of a data file of the
// Writer, when the caller ends the file after the item at which its Size
// reached DataFileSizeTarget, as a step does. Each item adds
// block.ItemFieldsSize bytes or more to Size, so the file has at most
// DataFileSizeTarget / block.ItemFieldsSize items, rounded up, and as many
// data blocks. Each index block but the last of its level holds two handles
// or more, so the index has at most 1 + log2 of that levels, rounded up.
func MaxHeight(f base.Fixed) int {
	target := uint64(max(f.DataFileSizeTarget, 1))
	blocks := (target + block.ItemFieldsSize - 1) / block.ItemFieldsSize
	return 1 + bits.Len64(blocks-1)
}
