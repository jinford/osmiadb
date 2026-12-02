// Package valuefile writes and reads the value files of the storage engine.
// A value file holds large values, apart from the data files. A data file
// holds a base.ValueRef in place of each such value.
//
// A value file is immutable. A Writer writes a new one under a temporary
// name, and returns its name: the SHA-256 of all its bytes. The caller
// renames the file. A Reader reads a value, or a part of a value, by its
// ordinal, and walks the ordinals with their keys. Copy writes chosen
// ordinals of a value file into a new value file with the same ID and the
// same ordinals.
//
// One value file holds the values of one group of keys (base.GroupFunc). The
// Writer refuses a key of another group.
//
// # Layout
//
// Every number is in little endian. A value file is four parts, one after
// another, with no gap:
//
//	the records    one record for each present ordinal, in ordinal order
//	the table      the state, the place, and the key of each ordinal
//	the properties the ID, the generation, and the chunk size
//	the tail       the places and the checksums of the table and the
//	               properties, and the format version; 40 bytes
//
// The manifest holds the CRC32C of the tail. The tail holds the CRC32C of
// the table and of the properties. The table holds the checksum of each
// value. The list of the chunk checksums of a value holds the CRC32C of each
// chunk. So each byte of the file has a checksum, and the chain of the
// checksums starts at the manifest.
//
// # Record
//
// A value of s bytes has n chunks: n is s divided by the chunk size c,
// rounded up. A value of 0 bytes has no chunk. Chunk i is the bytes from
// i*c to the smaller of (i+1)*c and s. The record of the value is:
//
//	size  field
//	4n    the CRC32C of each chunk
//	s     the bytes of the value
//
// The checksum of the value is the CRC32C of the 4n bytes of the chunk
// checksums. A base.ValueRef holds it. A read of a part of a value reads the
// chunk checksums, checks them against the checksum of the value, and then
// reads and checks only the chunks that the part touches.
//
// # Table
//
// The table has one entry for each ordinal from 0 to n-1. An ordinal is
// present or absent. An absent ordinal has no record, no key, and zeros in
// its other fields. A copy makes an ordinal absent when it does not copy its
// value. A read of an absent ordinal is corrupted data, because no reference
// that a read follows points to one. The body of the table is:
//
//	offset  size  field
//	0       4     n, the number of ordinals
//	4       4     e, the length of the extension
//	8       e     the extension, which this build skips
//	        n     the state of each ordinal: 1 present, 2 absent
//	        8n    the offset of the record in the file
//	        8n    the size of the value
//	        4n    the checksum of the value
//	        4n    the end of the key in the keys
//	        k     the keys, one after another
//
// The record of the first present ordinal starts at the offset 0. The record
// of each next present ordinal starts where the record before it ends. The
// table starts where the last record ends. At least one ordinal is present.
//
// # Properties
//
//	offset  size  field
//	0       8     the ID of the value file
//	8       8     the generation of the manifest of the step that wrote it
//	16      4     the chunk size, 1 or more
//	20      4     e, the length of the extension
//	24      e     the extension, which this build skips
//
// The file holds its chunk size, so that a reader splits the values as the
// writer did. A copy keeps the chunk size, so the checksum of each copied
// value stays the same, and the references to it stay right.
//
// # Tail
//
//	offset  size  field
//	0       8     the offset of the table
//	8       8     the size of the table
//	16      4     the CRC32C of the table
//	20      8     the offset of the properties
//	28      4     the size of the properties
//	32      4     the CRC32C of the properties
//	36      4     the format version, 1
//
// The table follows the records, the properties follow the table, and the
// tail follows the properties and ends the file.
//
// # Errors
//
// Each decoder accepts only one encoding of each part, and returns an error
// with the mark diskerr.ErrDataCorrupted for bytes that are not a part of
// this format. A Reader breaks the disk.FS with each such error, through
// disk.FS.Fail. An error that a caller causes, such as a key of another
// group or a part beyond the end of a value, has no mark and does not break
// the disk.FS. No error holds the bytes of a key or of a value.
//
// A Writer is for one goroutine at a time. The methods of a Reader are safe
// for concurrent use when the ReadAt of its File is. Open opens the file
// itself, and Close of the Reader closes it. OpenFile reads a File that the
// caller keeps open, such as a file of a cache of open files.
package valuefile
