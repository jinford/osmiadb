package manifest

import (
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// errDisk is the error of an operation that a faultFS fails.
var errDisk = syscall.EIO

// faultFS is a vfs.FS that records each operation that reaches it, and
// fails the operation at the index failAt of that record.
type faultFS struct {
	vfs.FS

	mu     sync.Mutex
	ops    []string // "kind path" of each operation, in order
	failAt int      // the index of the operation that fails, or -1
}

func newFaultFS(fsys vfs.FS) *faultFS { return &faultFS{FS: fsys, failAt: -1} }

// op records the operation of the kind on the path, and returns errDisk when
// it is the operation that fails.
func (f *faultFS) op(kind, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, kind+" "+path)
	if len(f.ops)-1 == f.failAt {
		return errDisk
	}
	return nil
}

// record returns a copy of the operations that reached f.
func (f *faultFS) record() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ops)
}

// changes are the kinds of the operations that change the disk.
var changes = []string{"create", "mkdir", "remove", "rename", "lock", "write", "sync", "syncdir"}

// changesIn returns the operations of ops that change the disk.
func changesIn(ops []string) []string {
	var out []string
	for _, o := range ops {
		kind, _, _ := strings.Cut(o, " ")
		if slices.Contains(changes, kind) {
			out = append(out, o)
		}
	}
	return out
}

func (f *faultFS) Create(name string) (vfs.File, error) {
	if err := f.op("create", name); err != nil {
		return nil, err
	}
	file, err := f.FS.Create(name)
	if err != nil {
		return nil, err
	}
	return &faultFile{File: file, fs: f, path: name}, nil
}

func (f *faultFS) Open(name string) (vfs.File, error) {
	if err := f.op("open", name); err != nil {
		return nil, err
	}
	file, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	return &faultFile{File: file, fs: f, path: name}, nil
}

func (f *faultFS) OpenDir(name string) (vfs.Dir, error) {
	d, err := f.FS.OpenDir(name)
	if err != nil {
		return nil, err
	}
	return &faultDir{Dir: d, fs: f, path: name}, nil
}

func (f *faultFS) Mkdir(name string) error {
	if err := f.op("mkdir", name); err != nil {
		return err
	}
	return f.FS.Mkdir(name)
}

func (f *faultFS) Remove(name string) error {
	if err := f.op("remove", name); err != nil {
		return err
	}
	return f.FS.Remove(name)
}

func (f *faultFS) Rename(oldname, newname string) error {
	if err := f.op("rename", oldname+" "+newname); err != nil {
		return err
	}
	return f.FS.Rename(oldname, newname)
}

func (f *faultFS) List(name string) ([]string, error) {
	if err := f.op("list", name); err != nil {
		return nil, err
	}
	return f.FS.List(name)
}

func (f *faultFS) Stat(name string) (fs.FileInfo, error) {
	if err := f.op("stat", name); err != nil {
		return nil, err
	}
	return f.FS.Stat(name)
}

func (f *faultFS) Lock(name string) (io.Closer, error) {
	if err := f.op("lock", name); err != nil {
		return nil, err
	}
	c, err := f.FS.Lock(name)
	if err != nil {
		return nil, err
	}
	return &faultLock{Closer: c, fs: f, path: name}, nil
}

type faultFile struct {
	vfs.File
	fs   *faultFS
	path string
}

func (f *faultFile) Write(p []byte) (int, error) {
	if err := f.fs.op("write", f.path); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

func (f *faultFile) Sync() error {
	if err := f.fs.op("sync", f.path); err != nil {
		return err
	}
	return f.File.Sync()
}

func (f *faultFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.fs.op("read", f.path); err != nil {
		return 0, err
	}
	return f.File.ReadAt(p, off)
}

func (f *faultFile) Stat() (fs.FileInfo, error) {
	if err := f.fs.op("fstat", f.path); err != nil {
		return nil, err
	}
	return f.File.Stat()
}

func (f *faultFile) Close() error {
	err := f.fs.op("close", f.path)
	if cerr := f.File.Close(); err == nil {
		err = cerr
	}
	return err
}

type faultDir struct {
	vfs.Dir
	fs   *faultFS
	path string
}

func (d *faultDir) Sync() error {
	if err := d.fs.op("syncdir", d.path); err != nil {
		return err
	}
	return d.Dir.Sync()
}

type faultLock struct {
	io.Closer
	fs   *faultFS
	path string
}

func (l *faultLock) Close() error {
	err := l.fs.op("unlock", l.path)
	if cerr := l.Closer.Close(); err == nil {
		err = cerr
	}
	return err
}

// breaks counts the calls of the function of a break of an FS.
type breaks struct {
	mu   sync.Mutex
	errs []error
}

func (b *breaks) on(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.errs = append(b.errs, err)
}

func (b *breaks) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.errs)
}

// newDisk returns an FS on fsys, and the record of its breaks.
func newDisk(fsys vfs.FS) (*disk.FS, *breaks) {
	b := &breaks{}
	return disk.New(fsys, b.on), b
}

// mustOpen opens the directory "kv" on fsys.
func mustOpen(t testing.TB, fsys vfs.FS) *Dir {
	t.Helper()
	d, err := Open(disk.New(fsys, nil), "kv")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// mustClose closes d.
func mustClose(t testing.TB, d *Dir) {
	t.Helper()
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
}

// list returns the names in the directory at path on fsys.
func list(t testing.TB, fsys vfs.FS, path string) []string {
	t.Helper()
	names, err := fsys.List(path)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// put writes a file of data at path on fsys.
func put(t testing.TB, fsys vfs.FS, path string, data []byte) {
	t.Helper()
	f, err := fsys.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
