package base

import (
	"encoding/binary"
	"fmt"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
)

// ValueFileID is the ID of a value file. The storage engine gives each new
// value file the next ID, and a rewrite of a value file keeps its ID.
type ValueFileID uint64

// ValueRef is a reference to a large value in a value file.
type ValueRef struct {
	// File is the ID of the value file.
	File ValueFileID
	// Ordinal is the number of the value in the value file.
	Ordinal uint32
	// Size is the size of the value, in bytes.
	Size uint64
	// Checksum is the checksum of the value: the CRC32C of the checksums of
	// its chunks.
	Checksum uint32
}

// ValueRefSize is the size of an encoded ValueRef.
//
// The layout, in little endian: the ID of the value file (8 bytes), the
// ordinal (4 bytes), the size (8 bytes), and the checksum (4 bytes).
const ValueRefSize = 24

// AppendValueRef appends the encoding of r to dst.
func AppendValueRef(dst []byte, r ValueRef) []byte {
	dst = binary.LittleEndian.AppendUint64(dst, uint64(r.File))
	dst = binary.LittleEndian.AppendUint32(dst, r.Ordinal)
	dst = binary.LittleEndian.AppendUint64(dst, r.Size)
	return binary.LittleEndian.AppendUint32(dst, r.Checksum)
}

// DecodeValueRef decodes a ValueRef from b, which must be ValueRefSize bytes.
// The error has the mark of corrupted data.
func DecodeValueRef(b []byte) (ValueRef, error) {
	if len(b) != ValueRefSize {
		return ValueRef{}, diskerr.Corrupted(fmt.Errorf("a value reference has %d bytes, want %d", len(b), ValueRefSize))
	}
	return ValueRef{
		File:     ValueFileID(binary.LittleEndian.Uint64(b[0:])),
		Ordinal:  binary.LittleEndian.Uint32(b[8:]),
		Size:     binary.LittleEndian.Uint64(b[12:]),
		Checksum: binary.LittleEndian.Uint32(b[20:]),
	}, nil
}
