package statemachine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"maps"
	"slices"
)

// Digest is the state digest: a SHA-256 hash of all state of a Machine. Two
// Machines with the same state have the same digest, whatever entries built
// the state. A change to any part of the state changes the digest.
type Digest [sha256.Size]byte

// String returns the digest in lowercase hexadecimal.
func (d Digest) String() string { return hex.EncodeToString(d[:]) }

// Digest returns the state digest of m. It hashes the applied LSN, the
// leader time, each key and value of the Table / State layer in the order of
// the keys, and each event of each stream of the Stream layer in the order of
// the streams. Every byte string has its length before it, so that two
// different states never hash the same bytes.
func (m *Machine) Digest() Digest {
	w := digestWriter{h: sha256.New()}
	w.uint(uint64(m.applied))
	w.uint(uint64(m.leaderTime.Unix()))
	w.uint(uint64(m.leaderTime.Nanosecond()))
	keys := slices.Sorted(maps.Keys(m.table))
	w.uint(uint64(len(keys)))
	for _, k := range keys {
		w.bytes([]byte(k))
		w.bytes(m.table[k])
	}
	ids := slices.Sorted(maps.Keys(m.streams))
	w.uint(uint64(len(ids)))
	for _, id := range ids {
		events := m.streams[id]
		w.uint(uint64(id))
		w.uint(uint64(len(events)))
		for _, ev := range events {
			w.bytes(ev)
		}
	}
	var d Digest
	w.h.Sum(d[:0])
	return d
}

// digestWriter writes the parts of the state to a hash.
type digestWriter struct {
	h   hash.Hash
	buf [8]byte
}

// uint writes v as 8 bytes, big endian. A hash.Hash never fails to write.
func (w *digestWriter) uint(v uint64) {
	binary.BigEndian.PutUint64(w.buf[:], v)
	w.h.Write(w.buf[:])
}

// bytes writes the length of b, and then b.
func (w *digestWriter) bytes(b []byte) {
	w.uint(uint64(len(b)))
	w.h.Write(b)
}
