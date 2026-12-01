package kv

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"
	"sync/atomic"

	"github.com/osmiadb/osmia/internal/diskerr"
)

// guard holds the error that breaks a Store, and keeps Pebble from trying a
// failed write again.
//
// Pebble does not stop after a write or a sync fails. It tries a failed flush
// or compaction again at once, and again, with no end. When a write of its
// MANIFEST fails, it calls Fatalf of its logger, which panics. When the sync of
// the directory fails while it moves a marker file, it panics. But after a
// failed write or sync, the process must stop with no second try, because the
// disk can drop the data that a failed sync did not make durable.
//
// So until the Store starts to close Pebble, a failed write does not go back
// to Pebble. This includes the writes of the open of Pebble. The goroutine of
// Pebble that made the write breaks the Store, and then waits until the
// process ends. Each later write of the broken Store waits in the same way. No
// write reaches the disk after the failure, and no job of Pebble keeps a CPU
// busy with its tries. The goroutine that breaks the Store tells its owner,
// and each call of the Store that returns gets the error. The owner stops
// the process.
//
// Pebble also tries some failed reads again at once, with no end, such as
// the read of the stats of a file of the tables. Each try reports the error
// in the background, which breaks the Store. So after the Store broke, a
// failed read does not go back to Pebble either, and waits in the same way.
// A failed read before the break goes back, so that the call of the Store
// that made it returns the error.
//
// Pebble writes in the goroutine of its caller while it closes, and its Close
// waits for its jobs. During that time, the guard returns the error of each
// write to Pebble.
type guard struct {
	dir string

	// err holds the error that broke the Store. broken closes when err gets
	// it.
	err    atomic.Pointer[error]
	broken chan struct{}

	mu sync.Mutex
	// open is true until the Store starts to close Pebble.
	open bool
	// lock is the lock of the directory of the Store.
	lock *dirLock
	// onBroken is the function of the owner of the Store that fail calls. It
	// is nil until Open returns the Store, and when the owner gave none.
	onBroken func(err error)
}

func newGuard(dir string) *guard {
	return &guard{dir: dir, broken: make(chan struct{}), open: true}
}

// fail breaks the Store with err, unless an earlier error broke it. The
// goroutine that breaks the Store calls the function of listen itself. So the
// owner learns of the break without a call of the Store, and without another
// goroutine that must run first. From the break on, begin holds each later
// write, also while that function runs. broken closes after it returned.
func (g *guard) fail(err error) {
	g.mu.Lock()
	first := g.err.CompareAndSwap(nil, &err)
	onBroken := g.onBroken
	g.mu.Unlock()
	if !first {
		return
	}
	if onBroken != nil {
		onBroken(err)
	}
	close(g.broken)
}

// listen makes fail call onBroken when the Store breaks. It reports false,
// and fail calls nothing, when the Store broke before: Open then returns the
// error.
func (g *guard) listen(onBroken func(err error)) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure() != nil {
		return false
	}
	g.onBroken = onBroken
	return true
}

// failure returns the error that broke the Store, or nil.
func (g *guard) failure() error {
	if err := g.err.Load(); err != nil {
		return *err
	}
	return nil
}

// begin returns nil when an operation that changes the disk can run. After
// the Store broke, it returns the error that broke it, and while the Store is
// open, it does not return.
func (g *guard) begin() error {
	if err := g.failure(); err != nil {
		return g.stop(err)
	}
	return nil
}

// end returns err, the error of an operation that changes the disk, with the
// mark of a failed write. A failed operation breaks the Store, and while the
// Store is open, end then does not return. An error that a file does not
// exist is not a failure, because Pebble expects it, and handles it.
func (g *guard) end(err error) error {
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err = diskerr.WriteFailed(err)
	g.fail(fmt.Errorf("the key-value store in %s failed to write to the disk: %w", g.dir, err))
	return g.stop(err)
}

// read returns err, the error of an operation that reads the disk, with the
// mark of corrupted data. The end of a file, and an error that a file does not
// exist, are not errors of the disk. After the Store broke, a failed read
// goes to stop.
func (g *guard) read(err error) error {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err = diskerr.Corrupted(err)
	if g.failure() != nil {
		return g.stop(err)
	}
	return err
}

// stop returns err while Pebble opens or closes. While the Store is open, it
// does not return: the goroutine waits until the process ends.
func (g *guard) stop(err error) error {
	g.mu.Lock()
	open := g.open
	g.mu.Unlock()
	if open {
		select {}
	}
	return err
}

// close ends the time in which a failed write waits, unless the Store broke.
// It reports whether Pebble can close. After the Store broke, a goroutine of
// Pebble can wait in a write, and the Close of Pebble would wait for it.
func (g *guard) close() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failure() != nil {
		return false
	}
	g.open = false
	return true
}

// locked keeps l, the lock of the directory of the Store, and returns the
// lock that Pebble gets in its place.
func (g *guard) locked(l io.Closer) io.Closer {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lock = &dirLock{l: l}
	return g.lock
}

// unlock gives up the lock of the directory of a Store that leaves Pebble
// open, so that a Store can open the directory again.
func (g *guard) unlock() error {
	g.mu.Lock()
	l := g.lock
	g.mu.Unlock()
	if l == nil {
		return nil
	}
	if err := l.Close(); err != nil {
		return fmt.Errorf("give up the lock of the key-value store in %s: %w", g.dir, err)
	}
	return nil
}

// dirLock is the lock of the directory of a Store. Pebble and the guard can
// both give it up, and only the first Close gives it up.
type dirLock struct {
	once sync.Once
	l    io.Closer
	err  error
}

func (d *dirLock) Close() error {
	d.once.Do(func() { d.err = d.l.Close() })
	return d.err
}
