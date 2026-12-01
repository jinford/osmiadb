package engine

import (
	"errors"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/datafile"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
)

// outputs writes the new data files of one step, under temporary names, one
// after the other. The number of a file in the step is its index, from 0,
// and its generation is the generation of the manifest that the step writes.
// Each file has one slice, the range of its keys.
type outputs struct {
	e   *Engine
	gen uint64
	// noFilter makes the files with no filter, for level 6.
	noFilter bool

	// w writes the current file under the temporary name temp, or is nil.
	w    *datafile.Writer
	temp string

	news   []manifest.NewFile
	facts  []manifest.DataFile
	slices []base.Slice
	// bytes is the sum of the sizes of the finished files, and items the
	// sum of their items.
	bytes, items uint64
}

// open reports whether a file is open.
func (o *outputs) open() bool { return o.w != nil }

// size returns the bytes of the current file, as datafile.Writer.Size does.
func (o *outputs) size() int64 { return o.w.Size() }

// add adds the item to the current file, and opens a new file when none is
// open.
func (o *outputs) add(it base.Item) error {
	if o.w == nil {
		file, err := o.e.dir.CreateTemp()
		if err != nil {
			return err
		}
		o.temp = file.Name()
		o.w, err = datafile.NewWriter(file, datafile.Options{
			Version:    datafile.FormatVersion1,
			Fixed:      o.e.fixed,
			Group:      o.e.group,
			NoFilter:   o.noFilter,
			Generation: o.gen,
			Number:     uint32(len(o.news)),
		})
		if err != nil {
			return err
		}
	}
	return o.w.Add(it)
}

// finish finishes the current file, when one is open.
func (o *outputs) finish() error {
	if o.w == nil {
		return nil
	}
	res, err := o.w.Finish()
	o.w = nil
	if err != nil {
		return err
	}
	o.news = append(o.news, manifest.NewFile{Temp: o.temp, Name: res.Name})
	o.facts = append(o.facts, manifest.DataFile{
		Name:         res.Name,
		Size:         uint64(res.Size),
		TailChecksum: res.TailChecksum,
		Items:        res.Properties.Items,
		DeleteMarks:  res.Properties.Deletes,
		ValueRefs:    res.Properties.ValueRefs,
	})
	o.slices = append(o.slices, base.Slice{File: res.Name, Range: base.RangeOf(res.Properties.Smallest, res.Properties.Largest)})
	o.bytes += uint64(res.Size)
	o.items += res.Properties.Items
	return nil
}

// abort joins to err the error of the abort of the current file, when one
// is open. The finished files stay under their temporary names, and the
// next open removes them.
func (o *outputs) abort(err error) error {
	if o.w == nil {
		return err
	}
	w := o.w
	o.w = nil
	return errors.Join(err, w.Abort())
}
