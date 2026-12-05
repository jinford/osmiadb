// Package binaryfuse builds, encodes, decodes, and queries deterministic 8-bit
// 3-wise XOR Binary Fuse Filters.
//
// # Format
//
// An encoded filter is little-endian:
//
//	offset  size  field
//	0       8     seed
//	8       4     segmentCount (0 for an empty filter)
//	12      1     segmentLengthLog2 (0 for an empty filter, else 2..18)
//	13      L     fingerprints, L = (segmentCount + 2) << segmentLengthLog2
//
// An empty filter has segmentCount = 0, seed = 0, segmentLengthLog2 = 0, and
// no fingerprints (HeaderSize bytes total). A non-empty filter has
// segmentCount >= 1, segmentLengthLog2 in [2, 18], and exact fingerprint
// length L. Decode rejects any other encoding with diskerr.ErrDataCorrupted.
//
// # Determinism and lookups
//
// Build deduplicates input hashes in sorted order and tries seeds in a fixed
// deterministic sequence starting from a constant initial state, so identical
// key sets always produce byte-for-byte identical filters regardless of input
// order. MayContain hashes a key with a deterministic 64-bit mixer and reads
// three distinct fingerprint segments in O(1), with zero false negatives and
// an approximate 1/256 (0.39%) false positive rate.
package binaryfuse
