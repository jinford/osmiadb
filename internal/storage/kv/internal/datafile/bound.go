package datafile

import (
	"math/bits"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
)

// groupFieldsSize is the size of the fixed-width fields of one group in the
// properties: the length of its prefix and the bytes of its large values.
const groupFieldsSize = 4 + 8

// filterItemOverhead is the most bytes per item that the combined Binary Fuse
// Filter and depth-bounded SuRF hold: Binary Fuse <= 2 B/item plus SuRF
// <= 45.6875 B/item (at most 32.5 edges/item in a depth-64 trie plus 1.125
// suffix bytes/item).
const filterItemOverhead = 48

// ItemOverhead returns the most bytes beyond its raw bytes that a data file
// of the Writer holds for one item, with the fixed values f: the fields of
// the item in its data block, its share of the filter, a data block and its
// handle with a separator of freeSeparator bytes, an index block and its
// handle with such a separator, and the fields of a group. The package
// documentation derives it.
func ItemOverhead(f base.Fixed) int64 {
	dataBlock := int64(block.DataFixedSize + block.HandleFieldsSize + freeSeparator)
	indexBlock := int64(block.IndexFixedSize + block.HandleFieldsSize + freeSeparator)
	return block.ItemFieldsSize + filterItemOverhead + dataBlock + indexBlock + groupFieldsSize
}

// filterFixedSize is the most bytes of a filter block beyond filterItemOverhead
// bytes per item: the compression method (1), framing lengths (8), Binary Fuse
// header and small-n segment slack (13 + 128), SuRF header (9), LOUDS-Dense
// root slack (64), and bitvector rounding slack.
const filterFixedSize = 512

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
