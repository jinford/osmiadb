package binaryfuse

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"slices"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
)

// HeaderSize is the size of the fixed header of an encoded Binary Fuse Filter.
const HeaderSize = 13

const (
	minSegLog2 = 2
	maxSegLog2 = 18

	// seedInit is the fixed starting state for deterministic peeling seed
	// derivation.
	seedInit uint64 = 0x9e3779b97f4a7c15

	// maxAttemptsPerSize is the number of deterministic seeds tried before
	// widening segmentCount by one segment.
	maxAttemptsPerSize = 128
)

// Filter is a deterministic 8-bit 3-wise Binary Fuse Filter. Its zero value
// is an empty filter that matches no key. A decoded Filter points into the
// slice passed to Decode.
type Filter struct {
	seed               uint64
	segmentCount       uint32
	segmentLengthLog2  uint8
	segmentLength      uint32
	segmentLengthMask  uint32
	segmentCountLength uint32
	fingerprints       []byte
}

// HashKey returns a deterministic 64-bit hash of key.
func HashKey(key []byte) uint64 {
	const (
		k1 uint64 = 0x9e3779b97f4a7c15
		k2 uint64 = 0xbf58476d1ce4e5b9
		k3 uint64 = 0x94d049bb133111eb
	)
	n := uint64(len(key))
	h := n * k1
	for len(key) >= 8 {
		v := binary.LittleEndian.Uint64(key)
		h = mix64(h ^ (v * k2))
		key = key[8:]
	}
	if len(key) > 0 {
		var tail uint64
		for i, b := range key {
			tail |= uint64(b) << (8 * i)
		}
		h = mix64(h ^ (tail * k3))
	}
	return mix64(h ^ n)
}

// mix64 is the SplitMix64 bijective finalizer.
func mix64(z uint64) uint64 {
	z ^= z >> 30
	z *= 0xbf58476d1ce4e5b9
	z ^= z >> 27
	z *= 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// BuildKeys constructs a deterministic 8-bit Binary Fuse Filter for keys.
func BuildKeys(keys [][]byte) Filter {
	if len(keys) == 0 {
		return Filter{}
	}
	hashes := make([]uint64, len(keys))
	for i, k := range keys {
		hashes[i] = HashKey(k)
	}
	return Build(hashes)
}

// Build constructs a deterministic 8-bit Binary Fuse Filter for the 64-bit
// hashes. Build does not modify the caller's slice.
func Build(hashes []uint64) Filter {
	if len(hashes) == 0 {
		return Filter{}
	}
	unique := slices.Clone(hashes)
	slices.Sort(unique)
	unique = slices.Compact(unique)

	n := uint64(len(unique))
	segLog2 := segmentLengthLog2(n)
	segLen := uint32(1) << segLog2
	segMask := segLen - 1
	segCount := initialSegmentCount(n, segLen)

	reverseOrder := make([]uint64, len(unique))
	reverseSlot := make([]uint32, len(unique))

	var t2count []uint32
	var t2hash []uint64
	var alone []uint32

	for attempt := uint64(0); ; attempt++ {
		if attempt > 0 && attempt%maxAttemptsPerSize == 0 {
			segCount++
		}
		arrayLen := (uint64(segCount) + 2) << segLog2
		if uint64(len(t2count)) != arrayLen {
			t2count = make([]uint32, arrayLen)
			t2hash = make([]uint64, arrayLen)
			alone = make([]uint32, 0, arrayLen)
		} else {
			clear(t2count)
			clear(t2hash)
			alone = alone[:0]
		}

		seed := mix64(attempt + seedInit)
		segCountLen := segCount << segLog2

		for _, k := range unique {
			hash := mix64(k + seed)
			h0, h1, h2 := locations(hash, segLen, segMask, segCountLen)
			t2count[h0]++
			t2hash[h0] ^= hash
			t2count[h1]++
			t2hash[h1] ^= hash
			t2count[h2]++
			t2hash[h2] ^= hash
		}

		for i := range uint32(arrayLen) {
			if t2count[i] == 1 {
				alone = append(alone, i)
			}
		}

		stackSize := 0
		for len(alone) > 0 {
			last := len(alone) - 1
			slot := alone[last]
			alone = alone[:last]
			if t2count[slot] != 1 {
				continue
			}
			hash := t2hash[slot]
			h0, h1, h2 := locations(hash, segLen, segMask, segCountLen)
			reverseOrder[stackSize] = hash
			reverseSlot[stackSize] = slot
			stackSize++

			t2count[h0]--
			t2hash[h0] ^= hash
			if t2count[h0] == 1 {
				alone = append(alone, h0)
			}
			t2count[h1]--
			t2hash[h1] ^= hash
			if t2count[h1] == 1 {
				alone = append(alone, h1)
			}
			t2count[h2]--
			t2hash[h2] ^= hash
			if t2count[h2] == 1 {
				alone = append(alone, h2)
			}
		}

		if stackSize != len(unique) {
			continue
		}

		fps := make([]byte, arrayLen)
		for i := stackSize - 1; i >= 0; i-- {
			hash := reverseOrder[i]
			slot := reverseSlot[i]
			h0, h1, h2 := locations(hash, segLen, segMask, segCountLen)
			fps[slot] = fingerprint(hash) ^ fps[h0] ^ fps[h1] ^ fps[h2]
		}
		return Filter{
			seed:               seed,
			segmentCount:       segCount,
			segmentLengthLog2:  segLog2,
			segmentLength:      segLen,
			segmentLengthMask:  segMask,
			segmentCountLength: segCountLen,
			fingerprints:       fps,
		}
	}
}

// Empty reports whether f holds no keys.
func (f *Filter) Empty() bool { return len(f.fingerprints) == 0 }

// ByteSize returns the encoded byte length of f.
func (f *Filter) ByteSize() int { return HeaderSize + len(f.fingerprints) }

// MayContain reports whether key may be in the set that built f. When it
// returns false, key is guaranteed not to be in the set.
func (f *Filter) MayContain(key []byte) bool {
	return f.MayContainHash(HashKey(key))
}

// MayContainHash reports whether the key with hash keyHash may be in the set
// that built f. When it returns false, keyHash is guaranteed not to be in the
// set.
func (f *Filter) MayContainHash(keyHash uint64) bool {
	if len(f.fingerprints) == 0 {
		return false
	}
	hash := mix64(keyHash + f.seed)
	h0, h1, h2 := locations(hash, f.segmentLength, f.segmentLengthMask, f.segmentCountLength)
	return fingerprint(hash) == (f.fingerprints[h0] ^ f.fingerprints[h1] ^ f.fingerprints[h2])
}

// Append appends the canonical binary encoding of f to dst.
func Append(dst []byte, f Filter) []byte {
	le := binary.LittleEndian
	if len(f.fingerprints) == 0 {
		dst = le.AppendUint64(dst, 0)
		dst = le.AppendUint32(dst, 0)
		return append(dst, 0)
	}
	dst = le.AppendUint64(dst, f.seed)
	dst = le.AppendUint32(dst, f.segmentCount)
	dst = append(dst, f.segmentLengthLog2)
	return append(dst, f.fingerprints...)
}

// Decode decodes the canonical binary encoding of a Binary Fuse Filter. The
// returned Filter points into b without copying the fingerprint array.
func Decode(b []byte) (Filter, error) {
	if len(b) < HeaderSize {
		return Filter{}, corrupted("binary fuse filter has %d bytes, fewer than the %d-byte header", len(b), HeaderSize)
	}
	le := binary.LittleEndian
	seed := le.Uint64(b[0:8])
	segCount := le.Uint32(b[8:12])
	segLog2 := b[12]

	if segCount == 0 {
		if seed != 0 || segLog2 != 0 || len(b) != HeaderSize {
			return Filter{}, corrupted("empty binary fuse filter has non-canonical fields: seed %d, segment log2 %d, size %d", seed, segLog2, len(b))
		}
		return Filter{}, nil
	}
	if segLog2 < minSegLog2 || segLog2 > maxSegLog2 {
		return Filter{}, corrupted("binary fuse filter has segment log2 %d, which is not from %d to %d", segLog2, minSegLog2, maxSegLog2)
	}
	arrayLen := (uint64(segCount) + 2) << segLog2
	if arrayLen > math.MaxUint32 {
		return Filter{}, corrupted("binary fuse filter has array length %d, more than the %d limit", arrayLen, uint32(math.MaxUint32))
	}
	bodyLen := uint64(len(b) - HeaderSize)
	if bodyLen != arrayLen {
		return Filter{}, corrupted("binary fuse filter has %d fingerprint bytes, want %d", bodyLen, arrayLen)
	}
	segLen := uint32(1) << segLog2
	return Filter{
		seed:               seed,
		segmentCount:       segCount,
		segmentLengthLog2:  segLog2,
		segmentLength:      segLen,
		segmentLengthMask:  segLen - 1,
		segmentCountLength: segCount << segLog2,
		fingerprints:       b[HeaderSize:],
	}, nil
}

// locations maps hash to three distinct slot indices in three consecutive
// segments of length segLen (a power of two with mask segMask).
func locations(hash uint64, segLen, segMask, segCountLen uint32) (h0, h1, h2 uint32) {
	hi, _ := bits.Mul64(hash, uint64(segCountLen))
	h0 = uint32(hi)
	h1 = (h0 + segLen) ^ (uint32(hash>>18) & segMask)
	h2 = (h0 + 2*segLen) ^ (uint32(hash) & segMask)
	return h0, h1, h2
}

// fingerprint returns the 8-bit fingerprint of hash.
func fingerprint(hash uint64) byte {
	return byte(hash ^ (hash >> 32))
}

// segmentLengthLog2 returns floor(log_{3.33}(n) + 2.25) clamped to [2, 18]
// using exact integer thresholds for platform-independent determinism.
func segmentLengthLog2(n uint64) uint8 {
	switch {
	case n < 3:
		return 2
	case n < 9:
		return 3
	case n < 28:
		return 4
	case n < 92:
		return 5
	case n < 304:
		return 6
	case n < 1010:
		return 7
	case n < 3362:
		return 8
	case n < 11196:
		return 9
	case n < 37281:
		return 10
	case n < 124143:
		return 11
	case n < 413396:
		return 12
	case n < 1376608:
		return 13
	case n < 4584105:
		return 14
	case n < 15265070:
		return 15
	case n < 50832682:
		return 16
	case n < 169272832:
		return 17
	default:
		return 18
	}
}

// initialSegmentCount returns the initial number of segments (excluding the
// 2 trailing overlap segments) for n unique keys.
func initialSegmentCount(n uint64, segLen uint32) uint32 {
	var capacity uint64
	switch {
	case n >= 1_000_000:
		capacity = (n*9 + 7) / 8
	case n >= 100_000:
		capacity = (n*118 + 99) / 100
	case n >= 10_000:
		capacity = (n*5 + 3) / 4
	case n >= 1_000:
		capacity = (n*11 + 7) / 8
	case n >= 100:
		capacity = (n*13 + 7) / 8
	default:
		capacity = n * 2
	}
	totalSegs := (capacity + uint64(segLen) - 1) / uint64(segLen)
	if totalSegs < 3 {
		totalSegs = 3
	}
	return uint32(totalSegs - 2)
}

func corrupted(format string, args ...any) error {
	return diskerr.Corrupted(fmt.Errorf(format, args...))
}
