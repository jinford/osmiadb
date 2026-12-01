package kvtest

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/vfs"
)

// Factory opens a Store in the directory dir on fsys, as kv.Open does. The
// checks of this package open each Store through a Factory, so that they
// check any implementation of Store.
type Factory func(fsys vfs.FS, dir string, o kv.Options) (kv.Store, error)

// dir is the directory of the Store on the disk of a run.
const dir = "kv"

// Options are the options of a run.
type Options struct {
	// Seed is the seed of the list of operations, and of the random fates
	// of a stop.
	Seed uint64
	// Ops is the number of the operations of the list.
	Ops int
	// Exact asks that a Store that opens after a stop holds exactly the
	// batches that the last Flush or Close made durable. A stop while a
	// Flush or a Close runs may also leave the batches that it makes
	// durable. Without Exact, the Store may also hold any number of the
	// batches after the last Flush.
	Exact bool
	// NamesInOrder makes the random fate of a stop keep the changes of the
	// names in each directory as a prefix, in the order of the recording:
	// after the fate loses one change of a name in a directory, it loses
	// each later change in that directory too. A file system that journals
	// its names keeps them so. The store on Pebble relies on it: Pebble
	// creates a file and then a marker file that names it, and syncs the
	// directory once after both.
	NamesInOrder bool
}

// ErrMismatch is in the chain of the error of a check when the Store holds
// or reads what the model does not hold.
var ErrMismatch = errors.New("the store does not match the model")

// mismatch returns an error with ErrMismatch in its chain, and the message
// of the format.
func mismatch(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMismatch, fmt.Sprintf(format, args...))
}

// Run gives the operations of Generate(o.Seed, o.Ops) to a Store that open
// opens in the directory "kv" on fsys, and to the model. It compares each
// read of the Store and of its Views with the model, and the whole Store
// after each open and at the end. It closes the Store before it returns.
// The error of a failed run names the seed, and lists the operations.
func Run(open Factory, fsys vfs.FS, o Options) error {
	ops := Generate(o.Seed, o.Ops)
	r := &runner{open: open, fsys: fsys}
	if err := r.run(ops); err != nil {
		return describe(o.Seed, ops, err)
	}
	return nil
}

// describe adds the seed and the list of operations to the error of a run.
func describe(seed uint64, ops []Op, err error) error {
	return fmt.Errorf("the run of the seed %d failed: %w\nthe operations of the seed %d:\n%s", seed, err, seed, formatOps(ops))
}

// runner gives the operations of a list to a Store and to the model.
type runner struct {
	open Factory
	fsys vfs.FS
	// at, when it is not nil, is called before each operation with its
	// index, and before the last Close of the Store with the number of the
	// operations.
	at func(i int)
	// durable, when it is not nil, is called after each Flush and each
	// Close of the Store returned, with the number of the batches.
	durable func(batches int)

	// s is the Store while it is open, and h holds the batches.
	s kv.Store
	h History
	// views holds the Views that are open, by their numbers.
	views map[int]openView
}

// openView is a View that is open, and the number of the batches before
// it.
type openView struct {
	v       kv.View
	batches int
}

// run gives the operations of ops, and closes the Store at the end.
func (r *runner) run(ops []Op) (err error) {
	r.views = map[int]openView{}
	if r.s, err = r.open(r.fsys, dir, kv.Options{}); err != nil {
		return fmt.Errorf("open the store: %w", err)
	}
	defer func() {
		if r.s != nil {
			err = errors.Join(err, r.s.Close())
		}
	}()
	if err := r.checkAll("after the open"); err != nil {
		return err
	}
	for i, o := range ops {
		r.mark(i)
		if err := r.do(o); err != nil {
			return fmt.Errorf("operation %d, %v: %w", i, o, err)
		}
	}
	r.mark(len(ops))
	if err := r.checkAll("at the end"); err != nil {
		return err
	}
	return r.close()
}

// mark calls at, when it is not nil.
func (r *runner) mark(i int) {
	if r.at != nil {
		r.at(i)
	}
}

// madeDurable calls durable, when it is not nil.
func (r *runner) madeDurable() {
	if r.durable != nil {
		r.durable(r.h.Batches())
	}
}

// close closes the Store and its Views.
func (r *runner) close() error {
	s := r.s
	r.s = nil
	clear(r.views)
	if err := s.Close(); err != nil {
		return fmt.Errorf("close the store: %w", err)
	}
	r.madeDurable()
	return nil
}

// do gives the operation o to the Store and to the model.
func (r *runner) do(o Op) error {
	switch o.Kind {
	case OpWrite:
		record := appliedRecord(r.h.Batches() + 1)
		var b kv.Batch
		for _, w := range o.Writes {
			switch w.Kind {
			case Set:
				b.Set(w.Key, w.Value)
			case Delete:
				b.Delete(w.Key)
			case DeleteRange:
				b.DeleteRange(w.Key, w.End)
			default:
				return fmt.Errorf("the write %v has an unknown kind", w)
			}
		}
		b.SetApplied(record)
		if err := r.s.Write(&b); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		r.h.Add(o.Writes, record)
	case OpFlush:
		if err := r.s.Flush(); err != nil {
			return fmt.Errorf("flush: %w", err)
		}
		r.madeDurable()
	case OpView:
		if _, ok := r.views[o.View]; ok || o.View < 1 {
			return fmt.Errorf("the list opens view %d while it is open, or gives it a number less than 1", o.View)
		}
		v, err := r.s.View()
		if err != nil {
			return fmt.Errorf("open a view: %w", err)
		}
		r.views[o.View] = openView{v: v, batches: r.h.Batches()}
	case OpGet, OpScan:
		return r.read(o)
	case OpCloseView:
		v, ok := r.views[o.View]
		if !ok {
			return fmt.Errorf("the list closes view %d, which is not open", o.View)
		}
		delete(r.views, o.View)
		if err := v.v.Close(); err != nil {
			return fmt.Errorf("close view %d: %w", o.View, err)
		}
	case OpReopen:
		if err := r.close(); err != nil {
			return err
		}
		s, err := r.open(r.fsys, dir, kv.Options{})
		if err != nil {
			return fmt.Errorf("open the store again: %w", err)
		}
		r.s = s
		return r.checkAll("after the open")
	default:
		return fmt.Errorf("the operation has an unknown kind")
	}
	return nil
}

// read compares a read of an OpGet or of an OpScan with the model, and the
// applied record of the same reader.
func (r *runner) read(o Op) error {
	var reader kv.Reader = r.s
	applied := r.s.Applied
	batches := r.h.Batches()
	if o.View != 0 {
		v, ok := r.views[o.View]
		if !ok {
			return fmt.Errorf("the list reads view %d, which is not open", o.View)
		}
		reader, applied, batches = v.v, v.v.Applied, v.batches
	}
	who := fmt.Sprintf("%s, of the state after batch %d,", readerName(o.View), batches)
	want := r.h.After(batches)
	if o.Kind == OpGet {
		value, found, err := reader.Get(o.Key)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}
		wantValue, wantFound := want.Get(o.Key)
		if found != wantFound || string(value) != wantValue {
			return mismatch("%s reads %s at %s, want %s", who, describeValue(value, found), quote(o.Key), describeValue([]byte(wantValue), wantFound))
		}
	} else {
		got, err := scan(reader, o.Lower, o.Upper)
		if err != nil {
			return err
		}
		if wantPairs := want.Scan(o.Lower, o.Upper); !slices.Equal(got, wantPairs) {
			return mismatch("%s reads %s, want %s", who, formatPairs(got), formatPairs(wantPairs))
		}
	}
	return checkApplied(who, applied, want.Applied())
}

// checkAll compares every key of the Store, and its applied record, with
// the state after the last batch.
func (r *runner) checkAll(when string) error {
	batches := r.h.Batches()
	who := fmt.Sprintf("%s, the store, of the state after batch %d,", when, batches)
	got, err := scan(r.s, nil, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", when, err)
	}
	if want := r.h.After(batches).Scan(nil, nil); !slices.Equal(got, want) {
		return mismatch("%s holds %s, want %s", who, formatPairs(got), formatPairs(want))
	}
	return checkApplied(who, r.s.Applied, r.h.After(batches).Applied())
}

// checkApplied compares the applied record that applied returns with want.
func checkApplied(who string, applied func() ([]byte, error), want []byte) error {
	record, err := applied()
	if err != nil {
		return fmt.Errorf("read the applied record: %w", err)
	}
	if (record == nil) != (want == nil) || !bytes.Equal(record, want) {
		return mismatch("%s has the applied record %s, want %s", who, quote(record), quote(want))
	}
	return nil
}

// scan returns the pairs that reader reads from lower up to upper.
func scan(reader kv.Reader, lower, upper []byte) ([]Pair, error) {
	var got []Pair
	if err := reader.Scan(lower, upper, func(k, v []byte) error {
		got = append(got, Pair{string(k), string(v)})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("scan: %w", err)
	}
	return got, nil
}

// describeValue describes the value of a key for a message.
func describeValue(value []byte, found bool) string {
	if !found {
		return "no value"
	}
	return quote(value)
}
