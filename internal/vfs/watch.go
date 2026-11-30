package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/osmiadb/osmia/internal/testport"
)

// StallLimit is the longest time that a write or a sync on a Watch may take.
// A disk that stalls does not fail the call, so without a limit a commit
// waits for it without an end.
const StallLimit = 60 * time.Second

// ErrStalled is the error of a write or a sync that did not return within
// StallLimit.
var ErrStalled = errors.New("the call did not return")

// The faults of the test-only build. faultStall makes each write and each
// sync on a Watch block for ever. faultStallLimit makes StallLimit pass at
// once.
const (
	faultStall      = "stall"
	faultStallLimit = "disk_stall"
)

// stallLimit returns how long a write or a sync on a Watch may take.
func stallLimit() time.Duration {
	if testport.Enabled && testport.Fault(testport.Clock, faultStallLimit) {
		return 0
	}
	return StallLimit
}

// Watch is an FS that measures each write and each sync of another FS:
// File.Write, File.WriteAt, File.Sync, and Dir.Sync. When one of them does
// not return within StallLimit, Watch calls its function stalled with an
// error that wraps ErrStalled. The call itself goes on, and Watch returns its
// result when it returns. Watch passes the other operations to the other FS.
type Watch struct {
	fs      FS
	stalled func(err error)
}

// NewWatch returns a Watch that passes the operations to fsys, and calls
// stalled from its own goroutine for each write or sync that does not return
// within StallLimit.
func NewWatch(fsys FS, stalled func(err error)) *Watch {
	return &Watch{fs: fsys, stalled: stalled}
}

// measure runs call, the operation op on the path. It calls stalled when
// call does not return within the limit.
func (w *Watch) measure(op, path string, call func() error) error {
	limit := stallLimit()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			w.stalled(pathError(op, path, fmt.Errorf("%w within %s", ErrStalled, limit)))
		}
	})
	defer stop()
	if testport.Enabled && testport.Fault(testport.Disk, faultStall) {
		select {}
	}
	return call()
}

func (w *Watch) Create(name string) (File, error) {
	f, err := w.fs.Create(name)
	if err != nil {
		return nil, err
	}
	return &watchFile{w: w, file: f, path: name}, nil
}

func (w *Watch) Open(name string) (File, error) {
	f, err := w.fs.Open(name)
	if err != nil {
		return nil, err
	}
	return &watchFile{w: w, file: f, path: name}, nil
}

func (w *Watch) OpenReadWrite(name string) (File, error) {
	f, err := w.fs.OpenReadWrite(name)
	if err != nil {
		return nil, err
	}
	return &watchFile{w: w, file: f, path: name}, nil
}

func (w *Watch) OpenDir(name string) (Dir, error) {
	d, err := w.fs.OpenDir(name)
	if err != nil {
		return nil, err
	}
	return &watchDir{w: w, dir: d, path: name}, nil
}

func (w *Watch) Mkdir(name string) error { return w.fs.Mkdir(name) }

func (w *Watch) Remove(name string) error { return w.fs.Remove(name) }

func (w *Watch) Rename(oldname, newname string) error { return w.fs.Rename(oldname, newname) }

func (w *Watch) Link(oldname, newname string) error { return w.fs.Link(oldname, newname) }

func (w *Watch) List(name string) ([]string, error) { return w.fs.List(name) }

func (w *Watch) Stat(name string) (fs.FileInfo, error) { return w.fs.Stat(name) }

func (w *Watch) Lock(name string) (io.Closer, error) { return w.fs.Lock(name) }

func (w *Watch) Statfs(name string) (DiskSpace, error) { return w.fs.Statfs(name) }

// watchFile is an open file of a Watch.
type watchFile struct {
	w    *Watch
	file File
	path string
}

func (f *watchFile) Read(p []byte) (int, error) { return f.file.Read(p) }

func (f *watchFile) ReadAt(p []byte, off int64) (int, error) { return f.file.ReadAt(p, off) }

func (f *watchFile) Write(p []byte) (n int, err error) {
	err = f.w.measure("write", f.path, func() error {
		n, err = f.file.Write(p)
		return err
	})
	return n, err
}

func (f *watchFile) WriteAt(p []byte, off int64) (n int, err error) {
	err = f.w.measure("write", f.path, func() error {
		n, err = f.file.WriteAt(p, off)
		return err
	})
	return n, err
}

func (f *watchFile) Truncate(size int64) error { return f.file.Truncate(size) }

func (f *watchFile) Sync() error { return f.w.measure("sync", f.path, f.file.Sync) }

func (f *watchFile) Stat() (fs.FileInfo, error) { return f.file.Stat() }

func (f *watchFile) Close() error { return f.file.Close() }

// watchDir is an open directory of a Watch.
type watchDir struct {
	w    *Watch
	dir  Dir
	path string
}

func (d *watchDir) Sync() error { return d.w.measure("sync", d.path, d.dir.Sync) }

func (d *watchDir) Close() error { return d.dir.Close() }
