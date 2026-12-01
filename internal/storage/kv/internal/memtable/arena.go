package memtable

import (
	"sync/atomic"
)

// The sizes of the chunks. A chunk is twice as large as the chunk before it
// of its kind, from the smallest size up to the largest size.
const (
	minWordChunk = 512      // words, 4 KiB
	maxWordChunk = 32 << 10 // words, 256 KiB
	minByteChunk = 4 << 10
	maxByteChunk = 256 << 10
	// ownByteChunk is the size above which the bytes of one item get a chunk
	// of their own, so that a chunk wastes at most this many bytes at its
	// end.
	ownByteChunk = maxByteChunk / 4
)

// chunks are the chunks of a memtable and its large values. Insert appends
// to them. A reader reads a copy that Insert published, and the copy shares
// the arrays of the chunks with the copy of Insert.
type chunks struct {
	words [][]uint64
	bytes [][]byte
	large [][]byte
}

// arena is the state of the allocation, which only Insert reads and writes.
type arena struct {
	cur chunks
	// wordOff is the offset of the first free word in the last chunk of
	// words.
	wordOff int
	// byteCur is the index of the chunk of bytes that Insert fills, or -1
	// before the first one. byteOff is the offset of its first free byte.
	byteCur, byteOff int
	// wordGrow and byteGrow are the sizes of the next chunks.
	wordGrow, byteGrow int
}

// address returns the address of the offset off in the chunk i.
func address(i, off int) uint64 { return uint64(i)<<32 | uint64(off) }

// split returns the index of the chunk and the offset of the address a.
func split(a uint64) (i, off int) { return int(a >> 32), int(uint32(a)) }

// publish stores a copy of the chunks for the readers.
func (m *Memtable) publish() {
	c := m.a.cur
	m.pub.Store(&c)
}

// allocWords returns the address of k free words, and the chunk that holds
// them. k is at most the size of the smallest chunk of words.
func (m *Memtable) allocWords(k int) (uint64, []uint64) {
	a := &m.a
	n := len(a.cur.words)
	if n == 0 || a.wordOff+k > len(a.cur.words[n-1]) {
		size := a.wordGrow
		a.cur.words = append(a.cur.words, make([]uint64, size))
		a.wordGrow = min(2*a.wordGrow, maxWordChunk)
		a.wordOff = 0
		if n == 0 {
			a.wordOff = 1 // the address 0 is no address
		}
		n++
		m.size.Add(int64(size) * 8)
		m.publish()
	}
	addr := address(n-1, a.wordOff)
	a.wordOff += k
	return addr, a.cur.words[n-1]
}

// allocBytes returns the address of k free bytes, and the k bytes.
func (m *Memtable) allocBytes(k int) (uint64, []byte) {
	a := &m.a
	if a.byteCur >= 0 && a.byteOff+k <= len(a.cur.bytes[a.byteCur]) {
		addr := address(a.byteCur, a.byteOff)
		a.byteOff += k
		return addr, a.cur.bytes[a.byteCur][a.byteOff-k : a.byteOff]
	}
	if k > ownByteChunk {
		a.cur.bytes = append(a.cur.bytes, make([]byte, k))
		m.size.Add(int64(k))
		m.publish()
		i := len(a.cur.bytes) - 1
		return address(i, 0), a.cur.bytes[i]
	}
	size := max(a.byteGrow, k)
	a.cur.bytes = append(a.cur.bytes, make([]byte, size))
	a.byteGrow = min(2*a.byteGrow, maxByteChunk)
	a.byteCur, a.byteOff = len(a.cur.bytes)-1, k
	m.size.Add(int64(size))
	m.publish()
	return address(a.byteCur, 0), a.cur.bytes[a.byteCur][:k]
}

// addLarge keeps the large value v, and returns its index.
func (m *Memtable) addLarge(v []byte) uint64 {
	m.a.cur.large = append(m.a.cur.large, v[:len(v):len(v)])
	m.size.Add(int64(len(v)))
	m.publish()
	return uint64(len(m.a.cur.large) - 1)
}

// reader reads the chunks of a memtable through a copy of the list of the
// chunks. A reader is for one goroutine.
type reader struct {
	m *Memtable
	c *chunks
}

// reader returns a reader with the latest list of the chunks.
func (m *Memtable) reader() reader { return reader{m: m, c: m.pub.Load()} }

// wordChunk returns the chunk of words of the address a. A reader reaches
// a only through an atomic load that comes after the publication of the
// chunk, so the list that it loads again has the chunk.
func (r *reader) wordChunk(a uint64) ([]uint64, int) {
	i, off := split(a)
	if i >= len(r.c.words) {
		r.c = r.m.pub.Load()
	}
	return r.c.words[i], off
}

// word returns the word f of the node or the range deletion at a. Insert
// wrote it before it made a reachable.
func (r *reader) word(a uint64, f int) uint64 {
	c, off := r.wordChunk(a)
	return c[off+f]
}

// link returns the link at the level of the node at a.
func (r *reader) link(a uint64, level int) uint64 {
	c, off := r.wordChunk(a)
	return atomic.LoadUint64(&c[off+nodeLinks+level])
}

// bytes returns the n bytes at the address a. The slice has no room after
// its end, so an append to it does not write into the chunk.
func (r *reader) bytes(a uint64, n int) []byte {
	i, off := split(a)
	if i >= len(r.c.bytes) {
		r.c = r.m.pub.Load()
	}
	return r.c.bytes[i][off : off+n : off+n]
}

// large returns the large value with the index i.
func (r *reader) large(i uint64) []byte {
	if i >= uint64(len(r.c.large)) {
		r.c = r.m.pub.Load()
	}
	return r.c.large[i]
}
