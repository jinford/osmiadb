package kv

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	pvfs "github.com/cockroachdb/pebble/v2/vfs"

	"github.com/jinford/osmiadb/internal/vfs"
)

// pebbleFS gives Pebble an internal/vfs FS, so that Pebble reaches the disk
// only through it.
type pebbleFS struct {
	fs vfs.FS
}

var _ pvfs.FS = pebbleFS{}

// Create removes the file at name when it exists, because Pebble expects a
// new file in its place.
func (p pebbleFS) Create(name string, _ pvfs.DiskWriteCategory) (pvfs.File, error) {
	if err := p.fs.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := p.fs.Create(name)
	if err != nil {
		return nil, err
	}
	return pebbleFile{File: f}, nil
}

func (p pebbleFS) Link(oldname, newname string) error { return p.fs.Link(oldname, newname) }

func (p pebbleFS) Open(name string, opts ...pvfs.OpenOption) (pvfs.File, error) {
	f, err := p.fs.Open(name)
	if err != nil {
		return nil, err
	}
	file := pebbleFile{File: f}
	for _, o := range opts {
		o.Apply(file)
	}
	return file, nil
}

// OpenReadWrite makes the file at name when it does not exist, as Pebble
// expects.
func (p pebbleFS) OpenReadWrite(name string, _ pvfs.DiskWriteCategory, opts ...pvfs.OpenOption) (pvfs.File, error) {
	f, err := p.fs.OpenReadWrite(name)
	if errors.Is(err, fs.ErrNotExist) {
		f, err = p.fs.Create(name)
	}
	if err != nil {
		return nil, err
	}
	file := pebbleFile{File: f}
	for _, o := range opts {
		o.Apply(file)
	}
	return file, nil
}

func (p pebbleFS) OpenDir(name string) (pvfs.File, error) {
	d, err := p.fs.OpenDir(name)
	if err != nil {
		return nil, err
	}
	return pebbleDir{fs: p.fs, name: name, dir: d}, nil
}

func (p pebbleFS) Remove(name string) error { return p.fs.Remove(name) }

func (p pebbleFS) RemoveAll(name string) error { return vfs.RemoveAll(p.fs, name) }

func (p pebbleFS) Rename(oldname, newname string) error { return p.fs.Rename(oldname, newname) }

// ReuseForWrite renames the file at oldname to newname, and opens it for
// writing. It keeps the data of the file.
func (p pebbleFS) ReuseForWrite(oldname, newname string, category pvfs.DiskWriteCategory) (pvfs.File, error) {
	if err := p.fs.Rename(oldname, newname); err != nil {
		return nil, err
	}
	return p.OpenReadWrite(newname, category)
}

func (p pebbleFS) MkdirAll(dir string, _ os.FileMode) error { return vfs.MkdirAll(p.fs, dir) }

func (p pebbleFS) Lock(name string) (io.Closer, error) { return p.fs.Lock(name) }

func (p pebbleFS) List(dir string) ([]string, error) { return p.fs.List(dir) }

func (p pebbleFS) Stat(name string) (pvfs.FileInfo, error) {
	info, err := p.fs.Stat(name)
	if err != nil {
		return nil, err
	}
	return fileInfo{FileInfo: info}, nil
}

func (pebbleFS) PathBase(path string) string { return filepath.Base(path) }

func (pebbleFS) PathJoin(elem ...string) string { return filepath.Join(elem...) }

func (pebbleFS) PathDir(path string) string { return filepath.Dir(path) }

// GetDiskUsage returns the error of Pebble for an operation that the FS does
// not support, when the FS cannot read the space of the disk. Pebble then
// does without the space.
func (p pebbleFS) GetDiskUsage(path string) (pvfs.DiskUsage, error) {
	space, err := p.fs.Statfs(path)
	if errors.Is(err, errors.ErrUnsupported) {
		return pvfs.DiskUsage{}, errors.Join(pvfs.ErrUnsupported, err)
	}
	if err != nil {
		return pvfs.DiskUsage{}, err
	}
	return pvfs.DiskUsage{AvailBytes: space.Avail, TotalBytes: space.Total, UsedBytes: space.Used}, nil
}

func (pebbleFS) Unwrap() pvfs.FS { return nil }

// pebbleFile is a file of an internal/vfs FS, as Pebble sees it. A File has
// no descriptor and no way to sync a part of it, so SyncTo and SyncData sync
// the whole file, and Preallocate and Prefetch do nothing.
type pebbleFile struct {
	vfs.File
}

func (pebbleFile) Preallocate(int64, int64) error { return nil }

func (f pebbleFile) Stat() (pvfs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return fileInfo{FileInfo: info}, nil
}

func (f pebbleFile) SyncTo(int64) (bool, error) { return true, f.Sync() }

func (f pebbleFile) SyncData() error { return f.Sync() }

func (pebbleFile) Prefetch(int64, int64) error { return nil }

func (pebbleFile) Fd() uintptr { return pvfs.InvalidFd }

// pebbleDir is a directory of an internal/vfs FS, as Pebble sees it. Pebble
// only syncs and closes a directory, so the reads and the writes fail.
type pebbleDir struct {
	fs   vfs.FS
	name string
	dir  vfs.Dir
}

func (d pebbleDir) Close() error { return d.dir.Close() }

func (d pebbleDir) Read([]byte) (int, error) { return 0, d.isDir("read") }

func (d pebbleDir) ReadAt([]byte, int64) (int, error) { return 0, d.isDir("read") }

func (d pebbleDir) Write([]byte) (int, error) { return 0, d.isDir("write") }

func (d pebbleDir) WriteAt([]byte, int64) (int, error) { return 0, d.isDir("write") }

func (pebbleDir) Preallocate(int64, int64) error { return nil }

func (d pebbleDir) Stat() (pvfs.FileInfo, error) {
	info, err := d.fs.Stat(d.name)
	if err != nil {
		return nil, err
	}
	return fileInfo{FileInfo: info}, nil
}

func (d pebbleDir) Sync() error { return d.dir.Sync() }

func (d pebbleDir) SyncTo(int64) (bool, error) { return false, nil }

func (d pebbleDir) SyncData() error { return d.dir.Sync() }

func (pebbleDir) Prefetch(int64, int64) error { return nil }

func (pebbleDir) Fd() uintptr { return pvfs.InvalidFd }

// isDir returns the error of the operation op on the directory.
func (d pebbleDir) isDir(op string) error {
	return &fs.PathError{Op: op, Path: d.name, Err: syscall.EISDIR}
}

// fileInfo describes a file of an internal/vfs FS to Pebble. An FS does not
// tell the device of a file, so DeviceID is the zero DeviceID.
type fileInfo struct {
	fs.FileInfo
}

func (fileInfo) DeviceID() pvfs.DeviceID { return pvfs.DeviceID{} }
