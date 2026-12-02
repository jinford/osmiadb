package block

import (
	"fmt"
	"hash/crc32"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
)

// castagnoli is the table of CRC32C.
var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Checksum returns the CRC32C of b.
func Checksum(b []byte) uint32 { return crc32.Checksum(b, castagnoli) }

// ExtendChecksum returns the CRC32C of the bytes of crc and then b.
func ExtendChecksum(crc uint32, b []byte) uint32 { return crc32.Update(crc, castagnoli, b) }

// Verify returns an error with the mark of corrupted data when the CRC32C of
// b is not want. what names the bytes in the error.
func Verify(b []byte, want uint32, what string) error {
	if got := Checksum(b); got != want {
		return diskerr.Corrupted(fmt.Errorf("the %s of %d bytes has the checksum %#08x, want %#08x", what, len(b), got, want))
	}
	return nil
}

// Method is the compression method of a block.
type Method uint8

// MethodNone is no compression. It is the only method of the format version
// 1.
const MethodNone Method = 0

// Seal returns the physical block of body, with no compression, and its
// checksum.
func Seal(body []byte) (phys []byte, checksum uint32) {
	phys = make([]byte, 0, 1+len(body))
	phys = append(append(phys, byte(MethodNone)), body...)
	return phys, Checksum(phys)
}

// Unseal checks the physical block phys against checksum, its checksum from
// its parent, and returns its body. The body points into phys.
func Unseal(phys []byte, checksum uint32) ([]byte, error) {
	if err := Verify(phys, checksum, "block"); err != nil {
		return nil, err
	}
	if len(phys) == 0 {
		return nil, corrupted("a block has no byte of its compression method")
	}
	if m := Method(phys[0]); m != MethodNone {
		return nil, corrupted("a block has the compression method %d, and the format version 1 has only the method %d", m, MethodNone)
	}
	return phys[1:], nil
}

// corrupted returns an error with the mark of corrupted data.
func corrupted(format string, args ...any) error {
	return diskerr.Corrupted(fmt.Errorf(format, args...))
}
