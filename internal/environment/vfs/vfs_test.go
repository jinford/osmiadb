package vfs_test

import (
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
)

// disk is an implementation of vfs.FS that the tests of every implementation
// run on.
type disk struct {
	name string
	// open returns the disk, and a directory on it where the test works.
	open func(t *testing.T) (vfs.FS, string)
}

var disks = []disk{
	{"os", func(t *testing.T) (vfs.FS, string) { return vfs.OS{}, t.TempDir() }},
	{"mem", func(t *testing.T) (vfs.FS, string) {
		m := vfs.NewMem()
		must(t, vfs.MkdirAll(m, "/test/dir"))
		return m, "/test/dir"
	}},
}

// eachDisk runs test on each disk.
func eachDisk(t *testing.T, test func(t *testing.T, fsys vfs.FS, dir string)) {
	t.Helper()
	for _, d := range disks {
		t.Run(d.name, func(t *testing.T) {
			fsys, dir := d.open(t)
			test(t, fsys, dir)
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// fails fails the test when err is nil.
func fails(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s did not fail", what)
	}
}

// failsWith fails the test when err is not target.
func failsWith(t *testing.T, what string, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Errorf("%s = %v, want %v", what, err, target)
	}
}

func closeFile(t *testing.T, c io.Closer) {
	t.Helper()
	must(t, c.Close())
}

// writeFile makes a file at name with data, and syncs it when sync is true.
func writeFile(t *testing.T, fsys vfs.FS, name, data string, sync bool) {
	t.Helper()
	f, err := fsys.Create(name)
	must(t, err)
	_, err = f.Write([]byte(data))
	must(t, err)
	if sync {
		must(t, f.Sync())
	}
	closeFile(t, f)
}

func syncDir(t *testing.T, fsys vfs.FS, name string) {
	t.Helper()
	d, err := fsys.OpenDir(name)
	must(t, err)
	must(t, d.Sync())
	closeFile(t, d)
}

func readFile(t *testing.T, fsys vfs.FS, name string) string {
	t.Helper()
	b, err := vfs.ReadFile(fsys, name)
	must(t, err)
	return string(b)
}

func exists(t *testing.T, fsys vfs.FS, name string) bool {
	t.Helper()
	_, err := fsys.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	must(t, err)
	return true
}

func TestFilesKeepWhatIsWritten(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		name := filepath.Join(dir, "f")
		f, err := fsys.Create(name)
		must(t, err)
		_, err = f.Write([]byte("hello"))
		must(t, err)
		_, err = f.WriteAt([]byte(" world"), 5)
		must(t, err)
		must(t, f.Sync())
		if got := readFile(t, fsys, name); got != "hello world" {
			t.Errorf("data = %q, want %q", got, "hello world")
		}
		p := make([]byte, 5)
		if n, err := f.ReadAt(p, 6); err != nil || string(p[:n]) != "world" {
			t.Errorf("ReadAt at 6 = %q, %v, want %q", p[:n], err, "world")
		}
		if n, err := f.ReadAt(p, 9); !errors.Is(err, io.EOF) || string(p[:n]) != "ld" {
			t.Errorf("ReadAt past the end = %q, %v, want %q, EOF", p[:n], err, "ld")
		}
		// Read moves on from where Write stopped.
		if n, err := f.Read(p); err != nil || string(p[:n]) != " worl" {
			t.Errorf("Read after Write = %q, %v, want %q", p[:n], err, " worl")
		}
		r, err := fsys.Open(name)
		must(t, err)
		if n, err := r.Read(p); err != nil || string(p[:n]) != "hello" {
			t.Errorf("first Read of a new File = %q, %v, want %q", p[:n], err, "hello")
		}
		closeFile(t, r)
		must(t, f.Truncate(4))
		must(t, f.Truncate(6))
		if got := readFile(t, fsys, name); got != "hell\x00\x00" {
			t.Errorf("data after truncates = %q, want %q", got, "hell\x00\x00")
		}
		info, err := f.Stat()
		must(t, err)
		if info.Size() != 6 || info.IsDir() || info.Name() != "f" {
			t.Errorf("Stat = %s, size %d, dir %t, want f, size 6, not a dir", info.Name(), info.Size(), info.IsDir())
		}
		closeFile(t, f)
		fails(t, "a second Close", f.Close())
		_, err = f.Write([]byte("x"))
		fails(t, "Write on a closed file", err)

		// OpenReadWrite keeps the data, and writes from the beginning.
		f, err = fsys.OpenReadWrite(name)
		must(t, err)
		_, err = f.Write([]byte("j"))
		must(t, err)
		closeFile(t, f)
		if got := readFile(t, fsys, name); got != "jell\x00\x00" {
			t.Errorf("data after OpenReadWrite = %q, want %q", got, "jell\x00\x00")
		}
	})
}

func TestOpenFailsOnTheWrongPath(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		file := filepath.Join(dir, "file")
		missing := filepath.Join(dir, "missing")
		writeFile(t, fsys, file, "data", false)
		_, err := fsys.Create(file)
		failsWith(t, "Create on a file", err, fs.ErrExist)
		_, err = fsys.Create(dir)
		failsWith(t, "Create on a directory", err, fs.ErrExist)
		_, err = fsys.Create(filepath.Join(missing, "f"))
		failsWith(t, "Create in a missing directory", err, fs.ErrNotExist)
		_, err = fsys.Create(filepath.Join(file, "f"))
		fails(t, "Create under a file", err)
		_, err = fsys.Open(missing)
		failsWith(t, "Open on a missing file", err, fs.ErrNotExist)
		_, err = fsys.OpenReadWrite(missing)
		failsWith(t, "OpenReadWrite on a missing file", err, fs.ErrNotExist)
		_, err = fsys.Open(dir)
		fails(t, "Open on a directory", err)
		_, err = fsys.OpenReadWrite(dir)
		fails(t, "OpenReadWrite on a directory", err)
		_, err = fsys.OpenDir(file)
		fails(t, "OpenDir on a file", err)
		_, err = fsys.OpenDir(missing)
		failsWith(t, "OpenDir on a missing directory", err, fs.ErrNotExist)
		failsWith(t, "Mkdir on a file", fsys.Mkdir(file), fs.ErrExist)

		f, err := fsys.Open(file)
		must(t, err)
		_, err = f.Write([]byte("x"))
		fails(t, "Write on a file opened for reading", err)
		_, err = f.WriteAt([]byte("x"), 0)
		fails(t, "WriteAt on a file opened for reading", err)
		fails(t, "Truncate on a file opened for reading", f.Truncate(0))
		closeFile(t, f)
		if got := readFile(t, fsys, file); got != "data" {
			t.Errorf("data = %q, want %q", got, "data")
		}
	})
}

func TestDirectoriesHoldNames(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		sub := filepath.Join(dir, "sub")
		must(t, fsys.Mkdir(sub))
		writeFile(t, fsys, filepath.Join(dir, "b"), "", false)
		writeFile(t, fsys, filepath.Join(dir, "a"), "", false)
		writeFile(t, fsys, filepath.Join(sub, "c"), "", false)
		names, err := fsys.List(dir)
		must(t, err)
		if want := []string{"a", "b", "sub"}; !slices.Equal(names, want) {
			t.Errorf("List = %q, want %q", names, want)
		}
		_, err = fsys.List(filepath.Join(dir, "a"))
		fails(t, "List on a file", err)
		info, err := fsys.Stat(sub)
		must(t, err)
		if !info.IsDir() || info.Name() != "sub" {
			t.Errorf("Stat = %s, dir %t, want sub, a dir", info.Name(), info.IsDir())
		}
		syncDir(t, fsys, sub)

		fails(t, "Remove on a directory that is not empty", fsys.Remove(sub))
		failsWith(t, "Remove on a missing name", fsys.Remove(filepath.Join(dir, "missing")), fs.ErrNotExist)
		must(t, fsys.Remove(filepath.Join(sub, "c")))
		must(t, fsys.Remove(sub))
		must(t, fsys.Remove(filepath.Join(dir, "a")))
		names, err = fsys.List(dir)
		must(t, err)
		if want := []string{"b"}; !slices.Equal(names, want) {
			t.Errorf("List after Remove = %q, want %q", names, want)
		}
	})
}

func TestRenameMovesAndReplaces(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		path := func(name string) string { return filepath.Join(dir, name) }
		writeFile(t, fsys, path("a"), "a", false)
		writeFile(t, fsys, path("b"), "b", false)
		must(t, fsys.Rename(path("a"), path("c")))
		if exists(t, fsys, path("a")) || readFile(t, fsys, path("c")) != "a" {
			t.Error("Rename did not move a to c")
		}
		must(t, fsys.Rename(path("c"), path("b")))
		if exists(t, fsys, path("c")) || readFile(t, fsys, path("b")) != "a" {
			t.Error("Rename did not replace b")
		}

		must(t, fsys.Mkdir(path("d1")))
		writeFile(t, fsys, path("d1/f"), "f", false)
		must(t, fsys.Rename(path("d1"), path("d2")))
		if exists(t, fsys, path("d1")) || readFile(t, fsys, path("d2/f")) != "f" {
			t.Error("Rename did not move the directory d1 to d2")
		}
		must(t, fsys.Mkdir(path("d3")))
		failsWith(t, "Rename over an empty directory", fsys.Rename(path("d2"), path("d3")), fs.ErrExist)
		failsWith(t, "Rename of a file over a directory", fsys.Rename(path("b"), path("d3")), fs.ErrExist)
		fails(t, "Rename of a directory over a file", fsys.Rename(path("d3"), path("b")))
		fails(t, "Rename of a directory into itself", fsys.Rename(path("d2"), path("d2/x")))
		failsWith(t, "Rename of a missing name", fsys.Rename(path("missing"), path("x")), fs.ErrNotExist)
	})
}

func TestLinkGivesAFileASecondName(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
		writeFile(t, fsys, a, "one", false)
		must(t, fsys.Link(a, b))
		f, err := fsys.OpenReadWrite(b)
		must(t, err)
		_, err = f.WriteAt([]byte("two"), 0)
		must(t, err)
		closeFile(t, f)
		if got := readFile(t, fsys, a); got != "two" {
			t.Errorf("data through the first name = %q, want %q", got, "two")
		}
		failsWith(t, "Link to a name that exists", fsys.Link(a, b), fs.ErrExist)
		failsWith(t, "Link of a missing file", fsys.Link(filepath.Join(dir, "missing"), filepath.Join(dir, "c")), fs.ErrNotExist)
		fails(t, "Link of a directory", fsys.Link(dir, filepath.Join(dir, "c")))
		must(t, fsys.Remove(a))
		if got := readFile(t, fsys, b); got != "two" {
			t.Errorf("data through the second name after Remove of the first = %q, want %q", got, "two")
		}
	})
}

func TestLockIsExclusive(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		name := filepath.Join(dir, "LOCK")
		l, err := fsys.Lock(name)
		must(t, err)
		if !exists(t, fsys, name) {
			t.Error("Lock did not make the file")
		}
		_, err = fsys.Lock(name)
		fails(t, "a second Lock", err)
		closeFile(t, l)
		l, err = fsys.Lock(name)
		must(t, err)
		closeFile(t, l)
		_, err = fsys.Lock(filepath.Join(dir, "missing", "LOCK"))
		failsWith(t, "Lock in a missing directory", err, fs.ErrNotExist)
	})
}

func TestStatfsReturnsTheSpaceOfTheDisk(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		s, err := fsys.Statfs(dir)
		must(t, err)
		if s.Total == 0 || s.Used > s.Total || s.Avail > s.Total {
			t.Errorf("Statfs = %+v, want a total above 0 that holds the used and the free space", s)
		}
		_, err = fsys.Statfs(filepath.Join(dir, "missing"))
		failsWith(t, "Statfs on a missing path", err, fs.ErrNotExist)
	})
}

func TestMkdirAllAndRemoveAll(t *testing.T) {
	eachDisk(t, func(t *testing.T, fsys vfs.FS, dir string) {
		deep := filepath.Join(dir, "a", "b", "c")
		must(t, vfs.MkdirAll(fsys, deep))
		must(t, vfs.MkdirAll(fsys, deep))
		writeFile(t, fsys, filepath.Join(deep, "f"), "", false)
		fails(t, "MkdirAll over a file", vfs.MkdirAll(fsys, filepath.Join(deep, "f", "g")))
		must(t, vfs.RemoveAll(fsys, filepath.Join(dir, "a")))
		if exists(t, fsys, filepath.Join(dir, "a")) {
			t.Error("RemoveAll left the directory")
		}
		must(t, vfs.RemoveAll(fsys, filepath.Join(dir, "a")))
	})
}

func TestMemStartsRelativePathsAtTheRoot(t *testing.T) {
	m := vfs.NewMem()
	writeFile(t, m, "a", "data", false)
	if got := readFile(t, m, "/a"); got != "data" {
		t.Errorf("data at /a = %q, want %q", got, "data")
	}
	s, err := m.Statfs("/")
	must(t, err)
	if s.Used != 4 {
		t.Errorf("used space = %d, want 4", s.Used)
	}
}
