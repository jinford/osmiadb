package engine

import (
	"errors"
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/datafile"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
)

// flush runs the flush of the frozen memtable f, whose applied record is
// applied, on the state cur. It writes the newest item of each key into new
// data files, which are a new run of the level 0, and switches the manifest
// and the memtables in one change. Then it moves pinned memtables to files
// while their memory is above the limit. The caller holds stepMu. A failure
// breaks the engine, and flush returns the first error.
func (e *Engine) flush(f *mem, applied []byte, cur *manifest.State) error {
	gen := cur.Generation() + 1
	run, files, err := e.writeRun(f, cur, gen)
	if err != nil {
		return e.fs.Fail(fmt.Errorf("the flush to the generation %d: %w", gen, err))
	}
	b := cur.Edit()
	if applied != nil {
		b.SetApplied(applied)
	}
	if run != nil {
		b.SetRuns(0, append(slices.Clip(cur.Runs(0)), run))
	}
	next, err := b.Build()
	if err != nil {
		return e.fs.Fail(fmt.Errorf("the state of the flush to the generation %d: %w", gen, err))
	}
	if err := e.dir.Switch(next, files, func() {
		hook(beforeSwap)
		e.swap(next, f)
		hook(afterSwap)
	}); err != nil {
		return err
	}
	return e.movePinned()
}

// swap makes next the state in memory, and drops the flushed memtable f from
// the list of the memtables, in one change under mu. f stays pinned while a
// snapshot holds it. A freeze that waited for the flush runs in the same
// change.
func (e *Engine) swap(next *manifest.State, f *mem) {
	if splitSwap {
		e.mu.Lock()
		e.frozen = nil
		e.mu.Unlock()
		hook(betweenChanges)
	}
	e.mu.Lock()
	e.state = next
	e.frozen = nil
	e.durable = f.m.Last()
	e.pin(f.h, f.m.Size())
	e.signal()
	e.freezeIfWanted()
	e.mu.Unlock()
}

// writeRun writes the newest item of each key of the memtable f into new
// data files of the generation gen, under temporary names, and returns the
// run of their slices and the files. It drops a delete mark when no slice of
// cur holds its key, because no older item needs it to hide it. A new file
// starts when the file before it reached DataFileSizeTarget. writeRun reads
// no existing file. The run is nil when the memtable has no item to write.
func (e *Engine) writeRun(f *mem, cur *manifest.State, gen uint64) (*manifest.Run, []manifest.NewFile, error) {
	var (
		w     *datafile.Writer
		temp  string
		news  []manifest.NewFile
		facts []manifest.DataFile
		sl    []base.Slice
	)
	finish := func() error {
		res, err := w.Finish()
		w = nil
		if err != nil {
			return err
		}
		news = append(news, manifest.NewFile{Temp: temp, Name: res.Name})
		facts = append(facts, manifest.DataFile{
			Name:         res.Name,
			Size:         uint64(res.Size),
			TailChecksum: res.TailChecksum,
			Items:        res.Properties.Items,
			DeleteMarks:  res.Properties.Deletes,
			ValueRefs:    res.Properties.ValueRefs,
		})
		sl = append(sl, base.Slice{File: res.Name, Range: base.RangeOf(res.Properties.Smallest, res.Properties.Largest)})
		return nil
	}
	it := f.m.Newest()
	err := func() error {
		for ok := it.First(); ok; ok = it.Next() {
			item := it.Item()
			if item.Kind == base.KindDelete && (dropDeleteMarks || !holdsKey(cur, item.Key)) {
				continue
			}
			if w != nil && w.Size() >= e.fixed.DataFileSizeTarget {
				if err := finish(); err != nil {
					return err
				}
			}
			if w == nil {
				file, err := e.dir.CreateTemp()
				if err != nil {
					return err
				}
				temp = file.Name()
				w, err = datafile.NewWriter(file, datafile.Options{
					Version:    datafile.FormatVersion1,
					Fixed:      e.fixed,
					Group:      e.group,
					Generation: gen,
					Number:     uint32(len(news)),
				})
				if err != nil {
					return err
				}
			}
			if err := w.Add(item); err != nil {
				return err
			}
		}
		if err := it.Err(); err != nil {
			return err
		}
		if w != nil {
			return finish()
		}
		return nil
	}()
	if cerr := it.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		if w != nil {
			err = errors.Join(err, w.Abort())
		}
		return nil, nil, err
	}
	if len(sl) == 0 {
		return nil, nil, nil
	}
	run, err := manifest.NewRun(sl, facts)
	if err != nil {
		return nil, nil, err
	}
	return run, news, nil
}

// holdsKey reports whether a slice of a run of s holds key.
func holdsKey(s *manifest.State, key []byte) bool {
	for level := range manifest.NumLevels {
		for _, r := range s.Runs(level) {
			if _, ok := sliceOf(r, key); ok {
				return true
			}
		}
	}
	return false
}

// sliceOf returns the slice of the run r that holds key. ok is false when no
// slice holds it.
func sliceOf(r *manifest.Run, key []byte) (s base.Slice, ok bool) {
	ss := r.Slices()
	i, _ := slices.BinarySearchFunc(ss, key, func(s base.Slice, key []byte) int {
		if s.Range.Upper.After(key) {
			return 1
		}
		return -1
	})
	if i == len(ss) || !ss[i].Range.Contains(key) {
		return base.Slice{}, false
	}
	return ss[i], true
}
