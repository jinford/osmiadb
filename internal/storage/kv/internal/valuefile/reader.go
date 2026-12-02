package valuefile

import (
	"errors"
	"fmt"
	"iter"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// File is the open file that a Reader reads. *disk.Reader is a File. A
// failed ReadAt breaks the disk.FS of the Reader, and returns an error with
// the mark of corrupted data.
type File interface {
	// ReadAt reads len(p) bytes from the offset off. Fewer bytes is a
	// failure.
	ReadAt(p []byte, off int64) error
	// Size returns the size of the file.
	Size() int64
}

var _ File = (*disk.Reader)(nil)

// Reader reads a value file. Its methods are safe for concurrent use when
// the ReadAt of its File is: a Reader does not change after the open.
type Reader struct {
	d     *disk.FS
	f     File
	name  string
	props properties
	table table
	// closer is the file that Open opened, which Close closes, or nil.
	closer *disk.Reader
}

// Open opens the value file at path, and checks its tail against
// tailChecksum, its table, and its properties. Close closes the file.
func Open(d *disk.FS, path string, tailChecksum uint32) (*Reader, error) {
	f, err := d.Open(path)
	if err != nil {
		return nil, err
	}
	r, err := OpenFile(d, f, path, tailChecksum)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	r.closer = f
	return r, nil
}

// OpenFile reads the value file f, whose name for the errors is name, and
// checks its tail against tailChecksum, its table, and its properties. The
// caller keeps f open while it uses the Reader, and closes it: Close of the
// Reader does nothing.
func OpenFile(d *disk.FS, f File, name string, tailChecksum uint32) (*Reader, error) {
	r := &Reader{d: d, f: f, name: name}
	if err := r.load(tailChecksum); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Reader) load(tailChecksum uint32) error {
	size := r.f.Size()
	if size < TailSize {
		return r.fail(corrupted("the value file %s has %d bytes, fewer than its tail of %d bytes", r.name, size, TailSize))
	}
	var tb [TailSize]byte
	if err := r.f.ReadAt(tb[:], size-TailSize); err != nil {
		return err
	}
	if err := block.Verify(tb[:], tailChecksum, "tail of a value file"); err != nil {
		return r.fail(err)
	}
	t, err := decodeTail(tb[:], uint64(size))
	if err != nil {
		return r.fail(err)
	}
	pb := make([]byte, t.propsSize)
	if err := r.f.ReadAt(pb, int64(t.propsOffset)); err != nil {
		return err
	}
	if err := block.Verify(pb, t.propsChecksum, "properties of a value file"); err != nil {
		return r.fail(err)
	}
	if r.props, err = decodeProperties(pb); err != nil {
		return r.fail(err)
	}
	tbl := make([]byte, t.tableSize)
	if err := r.f.ReadAt(tbl, int64(t.tableOffset)); err != nil {
		return err
	}
	if err := block.Verify(tbl, t.tableChecksum, "table of a value file"); err != nil {
		return r.fail(err)
	}
	if r.table, err = decodeTable(tbl, r.props.chunkSize); err != nil {
		return r.fail(err)
	}
	if r.table.end != t.tableOffset {
		return r.fail(corrupted("the records of the value file %s end at %d, and its table starts at %d", r.name, r.table.end, t.tableOffset))
	}
	return nil
}

// fail breaks the disk.FS with err, and returns the first error.
func (r *Reader) fail(err error) error { return r.d.Fail(err) }

// ID returns the ID of the value file.
func (r *Reader) ID() base.ValueFileID { return r.props.id }

// Generation returns the generation of the manifest of the step that wrote
// the value file.
func (r *Reader) Generation() uint64 { return r.props.generation }

// ChunkSize returns the chunk size of the value file.
func (r *Reader) ChunkSize() int64 { return int64(r.props.chunkSize) }

// Ordinals returns the number of the ordinals of the value file, present and
// absent. The ordinals are from 0 to Ordinals()-1.
func (r *Reader) Ordinals() int { return r.table.len() }

// Entry is a present ordinal of a value file.
type Entry struct {
	// Key is the key of the item that holds the value. It points into the
	// Reader, and the caller does not change it.
	Key []byte
	// Ref is the reference to the value.
	Ref base.ValueRef
}

// Lookup returns the entry of the ordinal, and false when the ordinal is
// absent or not in the file.
func (r *Reader) Lookup(ordinal uint32) (Entry, bool) {
	if uint64(ordinal) >= uint64(r.table.len()) {
		return Entry{}, false
	}
	e := r.table.entry(int(ordinal))
	if !e.present {
		return Entry{}, false
	}
	return r.toEntry(ordinal, e), true
}

func (r *Reader) toEntry(ordinal uint32, e entry) Entry {
	return Entry{Key: e.key, Ref: base.ValueRef{File: r.props.id, Ordinal: ordinal, Size: e.size, Checksum: e.checksum}}
}

// All walks the present ordinals, in order, with their keys.
func (r *Reader) All() iter.Seq[Entry] {
	return func(yield func(Entry) bool) {
		for i := range r.table.len() {
			e := r.table.entry(i)
			if e.present && !yield(r.toEntry(uint32(i), e)) {
				return
			}
		}
	}
}

// entryOf returns the entry that ref names. A reference to an ordinal that
// the file does not hold, or with another size or checksum, is corrupted
// data, because a reference that a read follows names a present value.
func (r *Reader) entryOf(ref base.ValueRef) (entry, error) {
	if ref.File != r.props.id {
		return entry{}, r.fail(corrupted("a reference to the value file %d is read from the value file %d at %s", ref.File, r.props.id, r.name))
	}
	if uint64(ref.Ordinal) >= uint64(r.table.len()) {
		return entry{}, r.fail(corrupted("a reference to the ordinal %d is read from the value file %d, which has %d ordinals", ref.Ordinal, r.props.id, r.table.len()))
	}
	e := r.table.entry(int(ref.Ordinal))
	if !e.present {
		return entry{}, r.fail(corrupted("a reference to the ordinal %d is read from the value file %d, where it is absent", ref.Ordinal, r.props.id))
	}
	if e.size != ref.Size || e.checksum != ref.Checksum {
		return entry{}, r.fail(corrupted("a reference to the ordinal %d of the value file %d has the size %d and the checksum %#08x, and the file has %d and %#08x", ref.Ordinal, r.props.id, ref.Size, ref.Checksum, e.size, e.checksum))
	}
	return e, nil
}

// ReadValue reads the whole value that ref names, and appends it to dst.
func (r *Reader) ReadValue(dst []byte, ref base.ValueRef) ([]byte, error) {
	e, err := r.entryOf(ref)
	if err != nil {
		return dst, err
	}
	n := len(dst)
	dst = append(dst, make([]byte, e.size)...)
	if err := r.readChunks(e, dst[n:], 0); err != nil {
		return dst[:n], err
	}
	return dst, nil
}

// ReadAt reads len(p) bytes of the value that ref names, from the offset off
// in the value. It reads and checks only the chunks that the bytes touch.
func (r *Reader) ReadAt(ref base.ValueRef, p []byte, off uint64) error {
	e, err := r.entryOf(ref)
	if err != nil {
		return err
	}
	if off > e.size || uint64(len(p)) > e.size-off {
		return fmt.Errorf("read %d bytes at the offset %d of the value %d of the value file %d, which has %d bytes", len(p), off, ref.Ordinal, r.props.id, e.size)
	}
	if len(p) == 0 {
		return nil
	}
	c := uint64(r.props.chunkSize)
	first := off / c * c
	last := min((off+uint64(len(p))-1)/c*c+c, e.size)
	if first == off && last == off+uint64(len(p)) {
		return r.readChunks(e, p, first)
	}
	buf := make([]byte, last-first)
	if err := r.readChunks(e, buf, first); err != nil {
		return err
	}
	copy(p, buf[off-first:])
	return nil
}

// readChunks reads into p the bytes of the value of e from the offset from,
// which is the start of a chunk. p ends at the end of a chunk. It checks the
// list of the chunk checksums against the checksum of the value, and each
// chunk that it reads against the list.
func (r *Reader) readChunks(e entry, p []byte, from uint64) error {
	n := chunkCount(e.size, r.props.chunkSize)
	sums := make([]byte, 4*n)
	if err := r.f.ReadAt(sums, int64(e.offset)); err != nil {
		return err
	}
	if err := block.Verify(sums, e.checksum, "chunk checksums of a value"); err != nil {
		return r.fail(err)
	}
	if len(p) == 0 {
		return nil
	}
	if err := r.f.ReadAt(p, int64(e.offset+4*n+from)); err != nil {
		return err
	}
	c := uint64(r.props.chunkSize)
	for at := uint64(0); at < uint64(len(p)); at += c {
		i := (from + at) / c
		if err := block.Verify(p[at:min(at+c, uint64(len(p)))], le.Uint32(sums[4*i:]), "chunk of a value"); err != nil {
			return r.fail(err)
		}
	}
	return nil
}

// Close closes the file that Open opened. After OpenFile, it does nothing.
func (r *Reader) Close() error {
	if r.closer == nil {
		return nil
	}
	return r.closer.Close()
}
