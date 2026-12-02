package kv

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/cockroachdb/pebble/v2"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// The keys of Pebble have a first byte that tells what they hold. Each key
// of the Store is in Pebble after dataPrefix. The applied record is at
// appliedKey, which sorts before every key of the Store.
const (
	metaPrefix byte = 0x00
	dataPrefix byte = 0x01
)

var appliedKey = []byte{metaPrefix, 'a'}

// formatMajorVersion is the format of the files of Pebble. It is fixed, so
// that a new release of Pebble does not change the format on the disk. It
// is the first format that can separate large values from the keys.
const formatMajorVersion = pebble.FormatValueSeparation

// pebbleStore is a Store on Pebble.
type pebbleStore struct {
	db  *pebble.DB
	dir string
	// g holds the error that broke the store.
	g *guard
	// flushes is the number of the flushes that the store asked for that
	// run: the calls of Flush, and the compactions of the deleted ranges.
	flushes *atomic.Int32

	closed atomic.Bool

	// mu guards views, made, waiting, and the change of closed of each View.
	mu sync.Mutex
	// views holds the Views that are open.
	views map[*pebbleView]struct{}
	// made is the number of the Views that the store made.
	made uint64
	// waiting holds the deleted ranges that wait for their compaction, in
	// the order of their Writes.
	waiting []deletedRange

	// wake wakes the goroutine that compacts the deleted ranges.
	wake chan struct{}
	// fileDeleted wakes that goroutine when Pebble deleted a file of its
	// tables, while it waits for the deletions at its hold.
	fileDeleted chan struct{}
	// cancelReclaim ends that goroutine, which closes reclaimed when it
	// returns.
	cancelReclaim context.CancelFunc
	reclaimed     chan struct{}
}

// Options are the options of Open. The zero Options are valid.
type Options struct {
	// OnBroken is the function that the Store calls when it breaks, with the
	// error that broke it. A Store writes its data to the disk in its own
	// goroutines, so it can break while none of its methods runs. Then no
	// method returns the error before the next call. The goroutine that
	// finds the failure calls OnBroken, once. A Flush that waits returns the
	// error after OnBroken returned. A Write that waits for a flush when the
	// Store breaks does not return, so OnBroken is the only way in which the
	// owner learns of that break. A server passes a function that stops the
	// process.
	//
	// OnBroken must not call the Store, because the goroutine can hold a
	// lock of Pebble. The Store does not call it for a failure while Open
	// runs: Open returns that error. OnBroken can be nil.
	OnBroken func(err error)
}

// The sizes of a memtable of Pebble: the size that the release build uses,
// and the size with the small thresholds of the test-only build.
const (
	memTableSize      = 4 << 20
	smallMemTableSize = 4 << 10
)

// sceneMemTableFlushed is the scene of a flush of a memtable that became
// full, while no call of Flush runs.
const sceneMemTableFlushed = "memtable_flushed"

// Open opens the Store in the directory dir on fsys, and makes the directory
// when it does not exist. A Store that opens finds every batch that a Flush
// or a Close made durable before. Only one Store can be open on a directory
// at a time.
func Open(fsys vfs.FS, dir string, o Options) (Store, error) {
	g := newGuard(dir)
	// flushes is the number of the flushes that the store asked for that
	// run. A flush that begins while none runs is a flush of a full memtable.
	flushes := new(atomic.Int32)
	fileDeleted := make(chan struct{}, 1)
	signalDeleted := func() {
		select {
		case fileDeleted <- struct{}{}:
		default:
		}
	}
	opts := &pebble.Options{
		FS:                 pebbleFS{fs: fsys, g: g},
		DisableWAL:         true,
		FormatMajorVersion: formatMajorVersion,
		MemTableSize:       uint64(testport.Threshold(memTableSize, smallMemTableSize)),
		Logger:             quietLogger{},
		EventListener: &pebble.EventListener{
			FlushBegin: func(pebble.FlushInfo) {
				if flushes.Load() == 0 {
					testport.Scene(sceneMemTableFlushed)
				}
			},
			TableDeleted:    func(pebble.TableDeleteInfo) { signalDeleted() },
			BlobFileDeleted: func(pebble.BlobFileDeleteInfo) { signalDeleted() },
			BackgroundError: func(err error) {
				g.fail(fmt.Errorf("the key-value store in %s failed to write its data in the background: %w", dir, err))
			},
			DataCorruption: func(info pebble.DataCorruptionInfo) {
				g.fail(diskerr.Corrupted(fmt.Errorf("the key-value store in %s found corrupted data in %s: %w", dir, info.Path, info.Details)))
			},
		},
	}
	// Pebble writes in the goroutine of its caller while it opens. pebble.Open
	// runs in a new goroutine, so that a failed write of the open waits in the
	// guard while Open returns the error.
	type opened struct {
		db  *pebble.DB
		err error
	}
	done := make(chan opened, 1)
	go func() {
		db, err := pebble.Open(dir, opts)
		done <- opened{db, err}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			if err := g.failure(); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("open the key-value store in %s: %w", dir, markCorruption(res.err))
		}
		if g.listen(o.OnBroken) {
			ctx, cancel := context.WithCancel(context.Background())
			s := &pebbleStore{
				db: res.db, dir: dir, g: g, flushes: flushes, views: map[*pebbleView]struct{}{},
				wake: make(chan struct{}, 1), fileDeleted: fileDeleted, cancelReclaim: cancel, reclaimed: make(chan struct{}),
			}
			go s.reclaim(ctx)
			return s, nil
		}
	case <-g.broken:
	}
	// The open broke the store, so Pebble stays open, as after a failed write
	// of an open Store.
	return nil, errors.Join(g.failure(), g.unlock())
}

// check returns the error that every method returns now, or nil.
func (s *pebbleStore) check() error {
	if s.closed.Load() {
		return ErrClosed
	}
	return s.g.failure()
}

// wait runs call, a call of Pebble that waits for a flush, in a new
// goroutine, and returns its error. When the store breaks first, wait returns
// the error that broke it: after a failed write, the flush waits in the write
// until the process ends, and call never returns.
func (s *pebbleStore) wait(call func() error) error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-s.g.broken:
		return s.g.failure()
	}
}

func (s *pebbleStore) Get(key []byte) ([]byte, bool, error) {
	if err := s.check(); err != nil {
		return nil, false, err
	}
	return s.get(s.db, dataKey(key))
}

// get returns the value at the key k of Pebble that r reads.
func (s *pebbleStore) get(r pebble.Reader, k []byte) ([]byte, bool, error) {
	v, closer, err := r.Get(k)
	if errors.Is(err, pebble.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read a key of the key-value store in %s: %w", s.dir, markCorruption(err))
	}
	value := clone(v)
	if err := closer.Close(); err != nil {
		return nil, false, fmt.Errorf("read a key of the key-value store in %s: %w", s.dir, err)
	}
	return value, true, nil
}

func (s *pebbleStore) Scan(lower, upper []byte, fn func(key, value []byte) error) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.scan(s.db, lower, upper, fn)
}

// scan calls fn with each key of the Store that r reads from lower up to
// upper, and its value, as Scan does.
func (s *pebbleStore) scan(r pebble.Reader, lower, upper []byte, fn func(key, value []byte) error) (err error) {
	bounds := &pebble.IterOptions{LowerBound: dataKey(lower), UpperBound: []byte{dataPrefix + 1}}
	if upper != nil {
		bounds.UpperBound = dataKey(upper)
	}
	iter, err := r.NewIter(bounds)
	if err != nil {
		return fmt.Errorf("scan the key-value store in %s: %w", s.dir, err)
	}
	defer func() {
		if cerr := iter.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("scan the key-value store in %s: %w", s.dir, cerr))
		}
	}()
	for valid := iter.First(); valid; valid = iter.Next() {
		v, err := iter.ValueAndErr()
		if err != nil {
			return fmt.Errorf("scan the key-value store in %s: %w", s.dir, markCorruption(err))
		}
		if err := fn(iter.Key()[1:], v); err != nil {
			return err
		}
	}
	if err := iter.Error(); err != nil {
		return fmt.Errorf("scan the key-value store in %s: %w", s.dir, markCorruption(err))
	}
	return nil
}

func (s *pebbleStore) Write(b *Batch) error {
	if err := s.check(); err != nil {
		return err
	}
	if len(b.ops) == 0 && b.applied == nil {
		return nil
	}
	pb := s.db.NewBatch()
	if err := s.fill(pb, b); err != nil {
		if cerr := pb.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("write a batch to the key-value store in %s: %w", s.dir, cerr))
		}
		return err
	}
	// Pebble applies the batch in the goroutine of the caller, so that a
	// Write hands nothing to another goroutine. Pebble makes a write wait
	// while it has too much data to flush. When that flush fails, the flush
	// waits in the guard until the process ends, and the write waits with
	// it: the call of Pebble does not return. The goroutine that met the
	// failure tells the owner of the store, who stops the process.
	var err error
	if aerr := s.db.Apply(pb, pebble.NoSync); aerr != nil {
		err = fmt.Errorf("write a batch to the key-value store in %s: %w", s.dir, aerr)
	} else {
		s.deleted(b)
	}
	if cerr := pb.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("write a batch to the key-value store in %s: %w", s.dir, cerr))
	}
	return err
}

// fill puts the writes of b in pb.
func (s *pebbleStore) fill(pb *pebble.Batch, b *Batch) error {
	for i := range b.ops {
		o := &b.ops[i]
		var err error
		switch o.kind {
		case opDeleteRange:
			end := []byte{dataPrefix + 1}
			if upper := b.endOf(o); upper != nil {
				end = dataKey(upper)
			}
			err = pb.DeleteRange(dataKey(b.keyOf(o)), end, nil)
		case opDelete:
			err = pb.Delete(dataKey(b.keyOf(o)), nil)
		case opSet:
			err = pb.Set(dataKey(b.keyOf(o)), b.valueOf(o), nil)
		default:
			err = fmt.Errorf("the write %d of the batch has the kind %d, which is not a kind", i, o.kind)
		}
		if err != nil {
			return fmt.Errorf("write a batch to the key-value store in %s: %w", s.dir, err)
		}
	}
	if b.applied != nil {
		if err := pb.Set(appliedKey, b.applied, nil); err != nil {
			return fmt.Errorf("write a batch to the key-value store in %s: %w", s.dir, err)
		}
	}
	return nil
}

func (s *pebbleStore) Applied() ([]byte, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	v, _, err := s.get(s.db, appliedKey)
	return v, err
}

func (s *pebbleStore) View() (View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Close marks the Store closed before it takes mu to close the Views,
	// and closes Pebble after that. So a View that passes this check is open
	// before Close closes the Views, and Close closes it.
	if err := s.check(); err != nil {
		return nil, err
	}
	s.made++
	v := &pebbleView{s: s, snap: s.db.NewSnapshot(), number: s.made}
	s.views[v] = struct{}{}
	return v, nil
}

// closeViews marks each open View as closed. With release, it also releases
// the snapshots of the Views, which must not remain open when Pebble closes.
// Without release, Pebble stays open after the Store broke, and closeViews
// does not call it.
func (s *pebbleStore) closeViews(release bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	for v := range s.views {
		v.closed.Store(true)
		if release {
			if cerr := v.snap.Close(); cerr != nil {
				err = errors.Join(err, fmt.Errorf("close a view of the key-value store in %s: %w", s.dir, cerr))
			}
		}
	}
	clear(s.views)
	return err
}

// pebbleView is a View on a snapshot of Pebble.
type pebbleView struct {
	s    *pebbleStore
	snap *pebble.Snapshot
	// number is the number of the View in the order in which the Store
	// made its Views, from 1.
	number uint64
	// closed is true after the View or its Store closed it.
	closed atomic.Bool
}

// check returns the error that every method of the View returns now, or nil.
func (v *pebbleView) check() error {
	if v.closed.Load() {
		return ErrClosed
	}
	return v.s.check()
}

func (v *pebbleView) Get(key []byte) ([]byte, bool, error) {
	if err := v.check(); err != nil {
		return nil, false, err
	}
	return v.s.get(v.snap, dataKey(key))
}

func (v *pebbleView) Scan(lower, upper []byte, fn func(key, value []byte) error) error {
	if err := v.check(); err != nil {
		return err
	}
	return v.s.scan(v.snap, lower, upper, fn)
}

func (v *pebbleView) Applied() ([]byte, error) {
	if err := v.check(); err != nil {
		return nil, err
	}
	record, _, err := v.s.get(v.snap, appliedKey)
	return record, err
}

// Close does not release the snapshot after the Store broke, because Pebble
// stays open then, and the process stops. When Close releases the snapshot,
// a deleted range that waited for the View can get its compaction.
func (v *pebbleView) Close() error {
	s := v.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.closed.Load() {
		return ErrClosed
	}
	v.closed.Store(true)
	delete(s.views, v)
	if err := s.g.failure(); err != nil {
		return err
	}
	if err := v.snap.Close(); err != nil {
		return fmt.Errorf("close a view of the key-value store in %s: %w", s.dir, err)
	}
	if len(s.waiting) > 0 {
		s.wakeReclaim()
	}
	return nil
}

func (s *pebbleStore) Flush() error {
	if err := s.check(); err != nil {
		return err
	}
	return s.flush()
}

// flush asks Pebble to flush, and waits until the flush ends or the store
// breaks. Any failure of the flush breaks the store, so that every later call
// returns it.
func (s *pebbleStore) flush() error {
	s.flushes.Add(1)
	defer s.flushes.Add(-1)
	if err := s.wait(s.db.Flush); err != nil {
		s.g.fail(fmt.Errorf("flush the key-value store in %s: %w", s.dir, err))
	}
	return s.g.failure()
}

// Close leaves Pebble open after the store broke, because a goroutine of
// Pebble can wait in a failed write, and the Close of Pebble would wait for
// it. Then Close gives up only the lock of the directory. The process stops
// after the error, which ends Pebble.
func (s *pebbleStore) Close() error {
	if s.closed.Swap(true) {
		return ErrClosed
	}
	s.stopReclaim()
	err := s.g.failure()
	if err == nil {
		err = s.flush()
	}
	if err != nil || !s.g.close() {
		return errors.Join(s.closeViews(false), s.g.failure(), s.g.unlock())
	}
	err = s.closeViews(true)
	if cerr := s.db.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the key-value store in %s: %w", s.dir, cerr))
	}
	// A job of Pebble in the background, such as the one that reads the
	// stats of a new file of the tables, can break the store until Pebble
	// closes.
	if broken := s.g.failure(); err == nil && broken != nil {
		err = broken
	}
	return err
}

// markCorruption marks err as corrupted data when Pebble found a checksum
// or a structure in a file that does not match. A read with an I/O error has
// its mark from pebbleFS already.
func markCorruption(err error) error {
	if pebble.IsCorruptionError(err) {
		return diskerr.Corrupted(err)
	}
	return err
}

// dataKey returns the key of Pebble that holds the key k of the Store.
func dataKey(k []byte) []byte {
	return append([]byte{dataPrefix}, k...)
}

// quietLogger drops the log lines of Pebble. They are not in the format of
// the logs of the server, and they can hold keys. Pebble returns each failure
// that matters to the caller, or reports it to the EventListener, which
// breaks the store. Fatalf stops the process, as Pebble expects, without the
// values of the message.
type quietLogger struct{}

func (quietLogger) Infof(string, ...any)  {}
func (quietLogger) Errorf(string, ...any) {}
func (quietLogger) Fatalf(format string, _ ...any) {
	panic("the key-value store stopped on a broken invariant: " + format)
}
