package kv

import (
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/cockroachdb/pebble/v2"

	"github.com/jinford/osmiadb/internal/diskerr"
	"github.com/jinford/osmiadb/internal/vfs"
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

	closed atomic.Bool
	// broken holds the error that broke the store. brokenCh closes when
	// broken gets it.
	broken   atomic.Pointer[error]
	brokenCh chan struct{}
}

// Open opens the Store in the directory dir on fsys, and makes the directory
// when it does not exist. A Store that opens finds every batch that a Flush
// or a Close made durable before. Only one Store can be open on a directory
// at a time.
func Open(fsys vfs.FS, dir string) (Store, error) {
	s := &pebbleStore{dir: dir, brokenCh: make(chan struct{})}
	opts := &pebble.Options{
		FS:                 pebbleFS{fs: fsys},
		DisableWAL:         true,
		FormatMajorVersion: formatMajorVersion,
		Logger:             quietLogger{},
		EventListener: &pebble.EventListener{
			BackgroundError: func(err error) {
				s.fail(fmt.Errorf("the key-value store in %s failed to write its data in the background: %w", dir, err))
			},
			DataCorruption: func(info pebble.DataCorruptionInfo) {
				s.fail(diskerr.Corrupted(fmt.Errorf("the key-value store in %s found corrupted data in %s: %w", dir, info.Path, info.Details)))
			},
		},
	}
	db, err := pebble.Open(dir, opts)
	if err != nil {
		return nil, fmt.Errorf("open the key-value store in %s: %w", dir, markCorruption(err))
	}
	s.db = db
	return s, nil
}

// fail breaks the store with err, unless an earlier error broke it.
func (s *pebbleStore) fail(err error) {
	if s.broken.CompareAndSwap(nil, &err) {
		close(s.brokenCh)
	}
}

// check returns the error that every method returns now, or nil.
func (s *pebbleStore) check() error {
	if s.closed.Load() {
		return ErrClosed
	}
	if err := s.broken.Load(); err != nil {
		return *err
	}
	return nil
}

func (s *pebbleStore) Get(key []byte) ([]byte, bool, error) {
	if err := s.check(); err != nil {
		return nil, false, err
	}
	return s.get(dataKey(key))
}

// get returns the value at the key k of Pebble.
func (s *pebbleStore) get(k []byte) ([]byte, bool, error) {
	v, closer, err := s.db.Get(k)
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

func (s *pebbleStore) Scan(lower, upper []byte, fn func(key, value []byte) error) (err error) {
	if err := s.check(); err != nil {
		return err
	}
	bounds := &pebble.IterOptions{LowerBound: dataKey(lower), UpperBound: []byte{dataPrefix + 1}}
	if upper != nil {
		bounds.UpperBound = dataKey(upper)
	}
	iter, err := s.db.NewIter(bounds)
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

func (s *pebbleStore) Write(b *Batch) (err error) {
	if err := s.check(); err != nil {
		return err
	}
	if len(b.ops) == 0 && b.applied == nil {
		return nil
	}
	pb := s.db.NewBatch()
	defer func() {
		if cerr := pb.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("write a batch to the key-value store in %s: %w", s.dir, cerr))
		}
	}()
	for _, o := range b.ops {
		var err error
		switch {
		case o.ranged:
			end := []byte{dataPrefix + 1}
			if o.end != nil {
				end = dataKey(o.end)
			}
			err = pb.DeleteRange(dataKey(o.key), end, nil)
		case o.delete:
			err = pb.Delete(dataKey(o.key), nil)
		default:
			err = pb.Set(dataKey(o.key), o.value, nil)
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
	if err := s.db.Apply(pb, pebble.NoSync); err != nil {
		return fmt.Errorf("write a batch to the key-value store in %s: %w", s.dir, err)
	}
	return nil
}

func (s *pebbleStore) Applied() ([]byte, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	v, _, err := s.get(appliedKey)
	return v, err
}

func (s *pebbleStore) Flush() error {
	if err := s.check(); err != nil {
		return err
	}
	return s.flush()
}

// flush asks Pebble to flush, and waits until the flush ends or the store
// breaks. Pebble tries a failed flush again and again, so a flush that fails
// never ends. A failed flush breaks the store, which ends the wait.
func (s *pebbleStore) flush() error {
	done, err := s.db.AsyncFlush()
	if err != nil {
		s.fail(fmt.Errorf("flush the key-value store in %s: %w", s.dir, err))
		return *s.broken.Load()
	}
	select {
	case <-done:
	case <-s.brokenCh:
	}
	if err := s.broken.Load(); err != nil {
		return *err
	}
	return nil
}

func (s *pebbleStore) Close() error {
	if s.closed.Swap(true) {
		return ErrClosed
	}
	var err error
	if broken := s.broken.Load(); broken != nil {
		err = *broken
	} else {
		err = s.flush()
	}
	if cerr := s.db.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the key-value store in %s: %w", s.dir, cerr))
	}
	// A job of Pebble in the background, such as the one that reads the
	// stats of a new file of the tables, can break the store until Pebble
	// closes.
	if broken := s.broken.Load(); err == nil && broken != nil {
		err = *broken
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
