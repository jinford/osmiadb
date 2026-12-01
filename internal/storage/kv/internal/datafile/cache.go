package datafile

import "github.com/osmiadb/osmia/internal/storage/kv/internal/base"

// Cache holds the bodies of checked blocks of data files. A block is named
// by the name of its file and the offset of its physical block in the file.
// The name of a data file is the hash of all its bytes, so a name and an
// offset name one block for as long as the file exists.
//
// A Reader puts in the Cache only blocks that it checked against their
// checksums, and uses the bodies that the Cache gives back without a second
// check. A Cache is safe for concurrent use.
type Cache interface {
	// Get appends the body of the block at offset of the file to dst, and
	// reports whether the Cache holds it.
	Get(dst []byte, file base.FileName, offset uint64) ([]byte, bool)
	// Add gives the Cache the body of the block at offset of the file. The
	// Cache copies body when it keeps it, and may keep nothing.
	Add(file base.FileName, offset uint64, body []byte)
}

// NoCache is a Cache that holds nothing.
type NoCache struct{}

var _ Cache = NoCache{}

// Get reports that the Cache does not hold the block.
func (NoCache) Get(dst []byte, _ base.FileName, _ uint64) ([]byte, bool) { return dst, false }

// Add keeps nothing.
func (NoCache) Add(base.FileName, uint64, []byte) {}
