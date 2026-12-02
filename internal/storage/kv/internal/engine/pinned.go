package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/datafile"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/memtable"
)

// heldMem is a memtable as the snapshots read it: in memory, or in its file
// after it moved.
type heldMem struct {
	// src is the form that a read reads. The move changes it in one store.
	src atomic.Pointer[memSource]

	// The fields below are guarded by Engine.mu.

	// refs is the number of the snapshots that hold the memtable.
	refs int
	// state says where the memtable is after its flush.
	state pinState
	// size is the memory of the memtable when its flush ended.
	size int64
	// path and fileSize are the path and the size of the file of the
	// memtable after it moved.
	path     string
	fileSize int64
}

// memSource is a form of a memtable: the memtable m in memory, or its moved
// form mv.
type memSource struct {
	m  *memtable.Memtable
	mv *memtable.Moved
}

// pinState says where a memtable is after its flush.
type pinState uint8

const (
	// unflushed is a memtable whose flush did not end.
	unflushed pinState = iota
	// inMemory is a pinned memtable in memory.
	inMemory
	// moving is a pinned memtable that the move writes into a file. Reads
	// still read it in memory.
	moving
	// moved is a pinned memtable that reads read from its file.
	moved
	// dropped is a flushed memtable that no snapshot holds.
	dropped
)

// pins are the pinned memtables: the flushed memtables that snapshots hold.
// Engine.mu guards them, except tempMade, which Engine.stepMu guards.
type pins struct {
	// list holds the pinned memtables, from the oldest flush.
	list []*heldMem
	// memory is the memory of the pinned memtables in memory, also while
	// they move, and disk is the bytes of the files of the moved ones.
	memory, disk int64
	// tempMade is true after the first move of the open made sure that the
	// temporary area exists.
	tempMade bool
}

func newHeldMem(m *memtable.Memtable) *heldMem {
	h := &heldMem{}
	h.src.Store(&memSource{m: m})
	return h
}

// get returns what the memtable knows of key at the number n.
func (h *heldMem) get(key []byte, n uint64) (base.Item, memtable.Lookup, error) {
	src := h.src.Load()
	if src.mv != nil {
		return src.mv.Get(key, n)
	}
	it, l := src.m.Get(key, n)
	return it, l, nil
}

// walk returns an iterator over the keys of r at the number n, and the range
// deletions of the memtable at n that overlap r, which hide the keys of the
// older places.
func (h *heldMem) walk(n uint64, r base.Range) (base.Iterator, *memtable.Deletions) {
	src := h.src.Load()
	if src.mv != nil {
		it := src.mv.Walk(n, r)
		return it, it.Deletions()
	}
	it := src.m.Walk(n, r)
	return it, it.Deletions()
}

// pin makes the memtable of h, whose flush ended and whose memory is size,
// a pinned memtable when a snapshot holds it. The caller holds mu.
func (e *Engine) pin(h *heldMem, size int64) {
	if h.refs == 0 {
		h.state = dropped
		return
	}
	h.state, h.size = inMemory, size
	e.pins.list = append(e.pins.list, h)
	e.pins.memory += size
}

// unpin drops the pinned memtable h, and returns the path of its file when
// the caller removes it. The caller holds mu.
func (e *Engine) unpin(h *heldMem) (path string, remove bool) {
	e.pins.list = slices.DeleteFunc(e.pins.list, func(p *heldMem) bool { return p == h })
	switch h.state {
	case inMemory, moving:
		// A memtable that moves keeps its memory until its form changes,
		// and the move removes the file that it wrote.
		e.pins.memory -= h.size
	case moved:
		e.pins.disk -= h.fileSize
		path, remove = h.path, true
	case unflushed, dropped:
	}
	h.state = dropped
	return path, remove
}

// release ends the hold of a snapshot on the memtables hs. It drops each
// pinned memtable that no snapshot holds any more, and removes its file
// before it returns.
func (e *Engine) release(hs []*heldMem) error {
	var paths []string
	e.mu.Lock()
	for _, h := range hs {
		h.refs--
		if h.refs > 0 || h.state == unflushed || h.state == dropped {
			continue
		}
		if p, ok := e.unpin(h); ok {
			paths = append(paths, p)
		}
	}
	e.mu.Unlock()
	return e.removeMoved(paths)
}

// dropPins drops each pinned memtable, at the Close of the engine, and
// returns the paths of the files to remove. The caller holds mu.
func (e *Engine) dropPins() []string {
	var paths []string
	for len(e.pins.list) > 0 {
		if p, ok := e.unpin(e.pins.list[0]); ok {
			paths = append(paths, p)
		}
	}
	return paths
}

// removeMoved removes the files of the moved memtables at paths. After a
// break, it removes nothing, and returns the first error.
func (e *Engine) removeMoved(paths []string) error {
	var err error
	for _, p := range paths {
		if rerr := e.fs.Remove(p); err == nil {
			err = rerr
		}
	}
	return err
}

// movePinned moves the oldest pinned memtables in memory to files, until
// their memory is not above PinnedMemtableMemoryMax. The step that ends a
// flush calls it: only the end of a flush adds to the memory of the pinned
// memtables. The caller holds stepMu, so one move runs at a time.
func (e *Engine) movePinned() error {
	for !noMove {
		e.mu.Lock()
		var h *heldMem
		if e.pins.memory > e.fixed.PinnedMemtableMemoryMax {
			for _, p := range e.pins.list {
				if p.state == inMemory {
					h = p
					break
				}
			}
		}
		if h == nil {
			e.mu.Unlock()
			return nil
		}
		h.state = moving
		m := h.src.Load().m
		e.mu.Unlock()
		if err := e.move(h, m); err != nil {
			return err
		}
	}
	return nil
}

// move writes the memtable m of h into a file of the temporary area, and
// then makes the reads of h read the file, in one change. When the last
// snapshot of h closed while the move wrote the file, move removes the file.
// A failure breaks the engine.
func (e *Engine) move(h *heldMem, m *memtable.Memtable) error {
	moveHook(moveStarts)
	mv, path, size, err := e.writeMoved(m)
	if err != nil {
		return e.fs.Fail(fmt.Errorf("the move of the memtable of the batches up to %d: %w", m.Last(), err))
	}
	moveHook(beforeMoveSwitch)
	e.mu.Lock()
	gone := h.state == dropped
	if !gone {
		if splitMove {
			h.src.Store(&memSource{m: emptyMemtable(e.fixed)})
			e.mu.Unlock()
			moveHook(betweenMoveChanges)
			e.mu.Lock()
		}
		h.src.Store(&memSource{mv: mv})
		h.state, h.path, h.fileSize = moved, path, size
		e.pins.memory -= h.size
		e.pins.disk += size
	}
	e.mu.Unlock()
	moveHook(afterMoveSwitch)
	if gone {
		return e.removeMoved([]string{path})
	}
	return nil
}

// emptyMemtable returns a frozen memtable with no batch.
func emptyMemtable(f base.Fixed) *memtable.Memtable {
	m := memtable.New(f)
	m.Freeze()
	return m
}

// writeMoved writes the moved form of the memtable m into a data file of the
// temporary area, and opens it. It returns the moved memtable, and the path
// and the size of the file.
func (e *Engine) writeMoved(m *memtable.Memtable) (*memtable.Moved, string, int64, error) {
	dir := filepath.Join(e.path, manifest.TempDir)
	if err := e.makeTemp(dir); err != nil {
		return nil, "", 0, err
	}
	f, err := e.fs.Create(filepath.Join(dir, fmt.Sprintf("%d%s", m.Last(), manifest.TempSuffix)))
	if err != nil {
		return nil, "", 0, err
	}
	temp := f.Name()
	w, err := datafile.NewWriter(f, datafile.Options{
		Version:    datafile.FormatVersion1,
		Fixed:      e.fixed,
		Group:      noGroup,
		NoFilter:   true,
		Generation: m.Last(),
	})
	if err != nil {
		return nil, "", 0, err
	}
	if err := m.WriteMoved(w); err != nil {
		return nil, "", 0, errors.Join(err, w.Abort())
	}
	res, err := w.Finish()
	if err != nil {
		return nil, "", 0, err
	}
	path := filepath.Join(dir, res.Name.String())
	if err := e.fs.Rename(temp, path); err != nil {
		return nil, "", 0, err
	}
	rd, err := datafile.Open(e.fs, &tempFile{fs: e.fs, path: path, size: res.Size}, res.Name, res.TailChecksum, e.blocks)
	if err != nil {
		return nil, "", 0, err
	}
	mv, err := memtable.OpenMoved(func(r base.Range) base.Iterator { return rd.Iter(r) }, e.fs.Fail)
	if err != nil {
		return nil, "", 0, err
	}
	return mv, path, res.Size, nil
}

// noGroup is the function of the groups of the keys of a moved memtable,
// whose keys are not the keys of the owner: one group of every key.
func noGroup([]byte) int { return 0 }

// makeTemp makes the temporary area at the path dir when it does not exist,
// and then syncs the directory of the engine, so that the name of the area
// is durable as each name that the engine makes. It checks once for each
// open. The caller holds stepMu.
func (e *Engine) makeTemp(dir string) error {
	if e.pins.tempMade {
		return nil
	}
	_, err := e.fs.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := e.fs.Mkdir(dir); err != nil {
			return err
		}
		if err := e.fs.SyncDir(e.path); err != nil {
			return err
		}
	case err != nil:
		return err
	}
	e.pins.tempMade = true
	return nil
}

// tempFile is a datafile.File of a moved memtable. It opens the file for
// each read, so that a moved memtable keeps no file open.
type tempFile struct {
	fs   *disk.FS
	path string
	size int64
}

var _ datafile.File = (*tempFile)(nil)

// ReadAt reads len(p) bytes from the offset off.
func (f *tempFile) ReadAt(p []byte, off int64) error {
	r, err := f.fs.Open(f.path)
	if err != nil {
		return err
	}
	err = r.ReadAt(p, off)
	if cerr := r.Close(); err == nil {
		err = cerr
	}
	return err
}

// Size returns the size of the file that its writer wrote.
func (f *tempFile) Size() int64 { return f.size }

// PinnedBytes returns the bytes that snapshots keep out of the current
// state. memory is the memory of the pinned memtables that did not move.
// disk is the bytes of the files of the moved memtables, and of the data
// files and the value files that snapshots and copies of the durable state
// keep and the current state does not name.
func (e *Engine) PinnedBytes() (memory, disk int64) {
	e.mu.Lock()
	memory, disk = e.pins.memory, e.pins.disk
	e.mu.Unlock()
	return memory, disk + int64(e.dir.HeldBytes())
}
