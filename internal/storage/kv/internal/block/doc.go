// Package block encodes and decodes the blocks of a data file: the data
// block, which holds items, and the index block, which holds the handles of
// other blocks. It also holds the CRC32C helpers that every checksum of the
// storage engine uses.
//
// Every number is in little endian. A decoder checks every byte before it
// returns, and returns an error with the mark diskerr.ErrDataCorrupted for
// bytes that are not a block of this format. A decoder accepts only one
// encoding of each block, so a decode and then an encode give the same
// bytes. A decoder does not copy: the block that it returns points into its
// input.
//
// # Physical block
//
// A block on the disk is one byte of the compression method, and then the
// payload. The checksum of the block is the CRC32C of all these bytes, and
// the parent of the block holds it. The format version 1 writes only the
// method 0, "none", whose payload is the body of the block. Seal makes a
// physical block from a body, and Unseal checks a physical block and returns
// its body.
//
// # Data block
//
// A data block holds n items (n is 1 or more), in the order of their keys,
// with no key twice. All the keys of the block share a prefix, which the
// block holds once: the longest prefix of the first key and the last key.
// The rest of a key is its suffix. The block holds each fixed-width field of
// the items in an array of its own, so a reader reaches any item without the
// items before it. The body is:
//
//	offset  size  field
//	0       4     n, the number of items
//	4       4     p, the length of the prefix
//	8       4     s, the length of all the suffixes
//	12      4     v, the length of all the values
//	16      4     e, the length of the extension
//	20      e     the extension, which this build skips
//	        p     the prefix
//	        n     the kinds of the items, one byte each
//	        4n    the heads: the first 4 bytes of each suffix, with 0 bytes
//	              after a suffix of fewer than 4 bytes
//	        4n    the end of each suffix in the suffixes
//	        4n    the end of each value in the values
//	        s     the suffixes, one after another
//	        v     the values, one after another
//
// A search compares the heads first, and reads a suffix only when the heads
// are the same. The value of a delete mark has 0 bytes. An empty value has 0
// bytes. The value of a value reference is the encoding of base.ValueRef.
//
// # Index block
//
// An index block holds n handles (n is 1 or more). A handle is the position
// of a child block in the file, its size, its checksum, and its separator: a
// key that is not before any key of the child, and that is before each key
// of the next child. The separators are in order, with no key twice. They share a prefix in the same way as the keys of a data block.
// The body is:
//
//	offset  size  field
//	0       4     n, the number of handles
//	4       4     p, the length of the prefix
//	8       4     s, the length of all the suffixes
//	12      4     e, the length of the extension
//	16      e     the extension, which this build skips
//	        p     the prefix
//	        4n    the heads of the suffixes
//	        4n    the end of each suffix in the suffixes
//	        8n    the position of each child
//	        4n    the size of each child
//	        4n    the checksum of each child
//	        s     the suffixes, one after another
//
// The child that can hold a key is the first child whose separator is not
// before the key.
package block
