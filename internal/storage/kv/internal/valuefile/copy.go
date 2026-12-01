package valuefile

import (
	"errors"
	"fmt"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/block"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// Copy writes the values of the chosen ordinals of src into a new value file
// at path, which is a temporary name. ordinals is in increasing order, with
// no ordinal twice, and each ordinal is present in src. The new file has the
// ID, the chunk size, and the number of ordinals of src. Each chosen ordinal
// has the same key and the same value as in src, so a reference to it stays
// right. Each other ordinal is absent, and the new file holds no byte of its
// key or its value. generation is the generation of the manifest of the step
// that copies.
//
// Copy checks each chunk that it reads. The caller renames the file to the
// name in the result, or removes it when Copy fails.
func Copy(d *disk.FS, src *Reader, ordinals []uint32, path string, generation uint64, syncInterval int64) (Result, error) {
	if len(ordinals) == 0 {
		return Result{}, fmt.Errorf("copy no ordinal of the value file %d", src.ID())
	}
	for i, o := range ordinals {
		if i > 0 && o <= ordinals[i-1] {
			return Result{}, fmt.Errorf("copy the ordinal %d of the value file %d after the ordinal %d", o, src.ID(), ordinals[i-1])
		}
		if _, ok := src.Lookup(o); !ok {
			return Result{}, fmt.Errorf("copy the ordinal %d of the value file %d, which does not hold it", o, src.ID())
		}
	}
	w, err := create(d, path, Options{ID: src.ID(), Generation: generation, ChunkSize: src.ChunkSize(), SyncInterval: syncInterval})
	if err != nil {
		return Result{}, err
	}
	if err := copyOrdinals(w, src, ordinals); err != nil {
		return Result{}, errors.Join(err, w.Abort())
	}
	return w.Finish()
}

// copyOrdinals writes the chosen ordinals of src to w, and makes the others
// absent. The table of w has room for them, because it holds no more
// ordinals and keys than the table of src.
func copyOrdinals(w *Writer, src *Reader, ordinals []uint32) error {
	next := 0
	for i := range src.Ordinals() {
		if next == len(ordinals) || ordinals[next] != uint32(i) {
			w.tb.addAbsent()
			continue
		}
		next++
		e := src.table.entry(i)
		if _, err := w.addRecord(e.key, e.size, e.checksum, func() error { return copyRecord(w, src, e) }); err != nil {
			return err
		}
	}
	return nil
}

// copyRecord writes the record of e from src to w, one chunk at a time, and
// checks each chunk.
func copyRecord(w *Writer, src *Reader, e entry) error {
	n := chunkCount(e.size, src.props.chunkSize)
	sums := make([]byte, 4*n)
	if err := src.f.ReadAt(sums, int64(e.offset)); err != nil {
		return err
	}
	if err := block.Verify(sums, e.checksum, "chunk checksums of a value"); err != nil {
		return src.fail(err)
	}
	if err := w.write(sums); err != nil {
		return err
	}
	c := uint64(src.props.chunkSize)
	buf := make([]byte, min(c, e.size))
	for i := range n {
		chunk := buf[:min(c, e.size-i*c)]
		if err := src.f.ReadAt(chunk, int64(e.offset+4*n+i*c)); err != nil {
			return err
		}
		if err := block.Verify(chunk, le.Uint32(sums[4*i:]), "chunk of a value"); err != nil {
			return src.fail(err)
		}
		if err := w.write(chunk); err != nil {
			return err
		}
	}
	return nil
}
