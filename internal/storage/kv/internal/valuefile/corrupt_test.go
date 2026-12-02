package valuefile

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// readFunc reads len(p) bytes of the value that ref names from the offset
// off. file is the bytes of the file that r reads.
type readFunc func(r *Reader, file []byte, ref base.ValueRef, p []byte, off uint64) error

func checkedRead(r *Reader, _ []byte, ref base.ValueRef, p []byte, off uint64) error {
	return r.ReadAt(ref, p, off)
}

// uncheckedRead is a deliberate defect: it reads the bytes of the value from
// the file, and checks no checksum.
func uncheckedRead(r *Reader, file []byte, ref base.ValueRef, p []byte, off uint64) error {
	e := r.table.entry(int(ref.Ordinal))
	start := e.offset + 4*chunkCount(e.size, r.props.chunkSize) + off
	copy(p, file[start:])
	return nil
}

// smallFiles returns two small value files with the chunk size 4: a written
// file, and a copy of some of its ordinals, which has absent ordinals.
func smallFiles(t *testing.T) []written {
	t.Helper()
	vals := randomValues(rand.New(rand.NewPCG(21, 22)), 5, 0, 3, 4, 9)
	for i := range vals {
		vals[i].key = vals[i].key[:3]
	}
	w := writeValues(t, vfs.NewMem(), "v.tmp", options(4), vals)
	r, _ := openFile(t, w.fsys, w.path, w.res.TailChecksum)
	keep := []uint32{1, 3, 4}
	res, err := Copy(disk.New(w.fsys, nil), r, keep, "c.tmp", 9, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	c := written{fsys: w.fsys, path: "c.tmp", res: res}
	for _, o := range keep {
		c.vals = append(c.vals, vals[o])
		c.refs = append(c.refs, w.refs[o])
	}
	return []written{w, c}
}

// changedByteProblems changes the byte at the offset at of the file of w,
// reads every part of every value with read, and copies every value. It
// returns each read and copy that gave a wrong result: a read or a copy
// that touches the byte must fail with corrupted data, and one that does not
// touch it must give the value.
func changedByteProblems(t *testing.T, w written, at int, read readFunc) []string {
	t.Helper()
	file := fileBytes(t, w.fsys, w.path)
	file[at] ^= 0xa5
	fsys := memWith(t, "v", file)
	d := disk.New(fsys, nil)
	r, err := Open(d, "v", w.res.TailChecksum)
	var problems []string
	if err != nil {
		if !errors.Is(err, diskerr.ErrDataCorrupted) || !errors.Is(d.Err(), diskerr.ErrDataCorrupted) {
			problems = append(problems, fmt.Sprintf("Open = %v, and the disk.FS has %v", err, d.Err()))
		}
		return problems
	}
	defer func() { _ = r.Close() }()
	// Open checks the table, the properties, and the tail. So a changed byte
	// that Open does not find is in a record.
	if uint64(at) >= r.table.end {
		problems = append(problems, fmt.Sprintf("Open of a file with a change in its metadata at %d succeeds", at))
		return problems
	}
	c := uint64(r.props.chunkSize)
	for i, v := range w.vals {
		ref := w.refs[i]
		e := r.table.entry(int(ref.Ordinal))
		n := chunkCount(e.size, r.props.chunkSize)
		inSums := uint64(at) >= e.offset && uint64(at) < e.offset+4*n
		inValue := uint64(at) >= e.offset+4*n && uint64(at) < e.offset+4*n+e.size
		chunk := (uint64(at) - e.offset - 4*n) / c
		for off := range len(v.value) + 1 {
			for size := range len(v.value) - off + 1 {
				touches := size > 0 && (inSums || inValue && chunk >= uint64(off)/c && chunk <= uint64(off+size-1)/c)
				p := make([]byte, size)
				err := read(r, file, ref, p, uint64(off))
				switch {
				case touches && !errors.Is(err, diskerr.ErrDataCorrupted):
					problems = append(problems, fmt.Sprintf("a read of %d bytes at %d of the ordinal %d touches the changed byte at %d and gives %v", size, off, ref.Ordinal, at, err))
				case !touches && (err != nil || !bytes.Equal(p, v.value[off:off+size])):
					problems = append(problems, fmt.Sprintf("a read of %d bytes at %d of the ordinal %d does not touch the changed byte at %d and gives %v or other bytes", size, off, ref.Ordinal, at, err))
				}
			}
		}
		if got, err := r.ReadValue(nil, ref); (inSums || inValue) != errors.Is(err, diskerr.ErrDataCorrupted) || err == nil && !bytes.Equal(got, v.value) {
			problems = append(problems, fmt.Sprintf("ReadValue of the ordinal %d with the changed byte at %d gives %v", ref.Ordinal, at, err))
		}
	}
	var all []uint32
	for e := range r.All() {
		all = append(all, e.Ref.Ordinal)
	}
	cd := disk.New(fsys, nil)
	cr, err := Open(cd, "v", w.res.TailChecksum)
	if err != nil {
		return append(problems, fmt.Sprintf("the second Open = %v", err))
	}
	defer func() { _ = cr.Close() }()
	if _, err := Copy(cd, cr, all, "copy.tmp", 1, 1<<20); !errors.Is(err, diskerr.ErrDataCorrupted) || !errors.Is(cd.Err(), diskerr.ErrDataCorrupted) {
		problems = append(problems, fmt.Sprintf("a copy of all the values with the changed byte at %d gives %v", at, err))
	}
	return problems
}

// TestAChangedByteIsReportedOnTheReadThatTouchesIt changes each byte of two
// small value files in turn. Each read and each copy that touches the byte
// fails with corrupted data, and each other read gives its value.
func TestAChangedByteIsReportedOnTheReadThatTouchesIt(t *testing.T) {
	for _, w := range smallFiles(t) {
		for at := range int(w.res.Size) {
			for _, p := range changedByteProblems(t, w, at, checkedRead) {
				t.Error(p)
			}
		}
	}
}

// TestTheCheckOfAChangedByteCanFail runs the check of a changed byte with a
// read that checks no checksum, and expects the check to report it.
func TestTheCheckOfAChangedByteCanFail(t *testing.T) {
	w := smallFiles(t)[0]
	r, _ := openFile(t, w.fsys, w.path, w.res.TailChecksum)
	e := r.table.entry(3)                                         // the value of 9 bytes
	at := int(e.offset + 4*chunkCount(e.size, r.props.chunkSize)) // the first byte of the value
	if len(changedByteProblems(t, w, at, uncheckedRead)) == 0 {
		t.Fatal("the check of a changed byte does not report a read that checks no checksum")
	}
}
