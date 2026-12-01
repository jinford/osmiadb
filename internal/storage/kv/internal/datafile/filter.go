package datafile

import (
	"encoding/binary"
	"fmt"
)

// maxProbes is the most probes of a Bloom filter.
const maxProbes = 30

// maxBloomBytes is the most bytes of the bits of a Bloom filter: a probe is
// a number of 32 bits.
const maxBloomBytes = (1<<32 - 1) / 8

// keyHash returns the hash of a key for a Bloom filter: its 64-bit FNV-1a,
// and then a mix that makes each bit of the result depend on each bit of the
// FNV-1a. Without the mix, keys that differ only in their last byte have
// high bits that differ little, and the filter has more false positives.
func keyHash(key []byte) uint64 {
	h := uint64(14695981039346656037)
	for _, c := range key {
		h ^= uint64(c)
		h *= 1099511628211
	}
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

// bloom is a decoded Bloom filter. It points into the body that
// decodeBloom read.
type bloom struct {
	probes uint32
	bits   []byte
	ext    []byte
}

// buildBloom returns the body of the Bloom filter of the keys whose hashes
// are hashes, with bitsPerKey bits for each key.
func buildBloom(hashes []uint64, bitsPerKey int64) []byte {
	nbits := max(uint64(len(hashes))*uint64(bitsPerKey), 64)
	probes := uint32(min(max(bitsPerKey*69/100, 1), maxProbes))
	f := bloom{probes: probes, bits: make([]byte, min((nbits+7)/8, maxBloomBytes))}
	for _, h := range hashes {
		f.each(h, func(byteAt int, mask byte) bool {
			f.bits[byteAt] |= mask
			return true
		})
	}
	return appendBloom(nil, f)
}

// each calls fn with the byte and the mask of each probe of the hash h, and
// stops when fn returns false.
func (f *bloom) each(h uint64, fn func(byteAt int, mask byte) bool) {
	nbits := uint32(8 * len(f.bits))
	h1, h2 := uint32(h), uint32(h>>32)
	for i := range f.probes {
		bit := (h1 + i*h2) % nbits
		if !fn(int(bit/8), 1<<(bit%8)) {
			return
		}
	}
}

// mayContain reports whether the key whose hash is h may be in the file. When
// it reports false, the key is not in the file.
func (f *bloom) mayContain(h uint64) bool {
	in := true
	f.each(h, func(byteAt int, mask byte) bool {
		in = f.bits[byteAt]&mask != 0
		return in
	})
	return in
}

// appendBloom appends the body of the Bloom filter f to dst.
func appendBloom(dst []byte, f bloom) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, f.probes)
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(f.ext)))
	dst = append(dst, f.ext...)
	return append(dst, f.bits...)
}

// decodeBloom decodes the body of a Bloom filter.
func decodeBloom(body []byte) (bloom, error) {
	r := reader{b: body}
	f := bloom{probes: r.u32()}
	f.ext = r.take(uint64(r.u32()))
	if r.err != nil {
		return bloom{}, fmt.Errorf("the Bloom filter of a data file: %w", r.err)
	}
	f.bits = body[r.off:]
	if f.probes == 0 || f.probes > maxProbes {
		return bloom{}, corrupted("the Bloom filter of a data file has %d probes, which is not from 1 to %d", f.probes, maxProbes)
	}
	if len(f.bits) == 0 {
		return bloom{}, corrupted("the Bloom filter of a data file has no bits")
	}
	if len(f.bits) > maxBloomBytes {
		return bloom{}, corrupted("the Bloom filter of a data file has %d bytes of bits, more than the %d bytes that a probe reaches", len(f.bits), maxBloomBytes)
	}
	return f, nil
}
