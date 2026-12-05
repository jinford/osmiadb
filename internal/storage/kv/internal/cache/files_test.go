package cache

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
	"github.com/osmiadb/osmia/internal/testkit/testworkers"
)

const testDir = "db"

// countFS is a vfs.FS on vfs.Mem that counts the opens and the open files,
// and fails or holds them on demand.
type countFS struct {
	vfs.FS

	mu        sync.Mutex
	opens     []string // the base names that Open opened, in order
	closed    []string // the base names that Close closed, in order
	failOpen  error
	failClose error
	panicOpen bool
	// hold, when set, is received from before each open.
	hold chan struct{}
}

func (c *countFS) Open(name string) (vfs.File, error) {
	c.mu.Lock()
	hold, failOpen, panicOpen := c.hold, c.failOpen, c.panicOpen
	c.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if panicOpen {
		panic("the open panics")
	}
	if failOpen != nil {
		return nil, failOpen
	}
	f, err := c.FS.Open(name)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.opens = append(c.opens, filepath.Base(name))
	c.mu.Unlock()
	return &countFile{File: f, fs: c, name: filepath.Base(name)}, nil
}

// openNow returns the number of files that are open.
func (c *countFS) openNow() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.opens) - len(c.closed)
}

type countFile struct {
	vfs.File
	fs   *countFS
	name string
}

func (f *countFile) Close() error {
	err := f.File.Close()
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	f.fs.closed = append(f.fs.closed, f.name)
	if f.fs.failClose != nil {
		return f.fs.failClose
	}
	return err
}

// newTestFiles writes n files, and returns a Files with the limit on them,
// the FS under it, and the names of the files. File i holds fileBytes(i).
func newTestFiles(t *testing.T, n, limit int) (*Files, *countFS, []base.FileName) {
	t.Helper()
	cfs := &countFS{FS: vfs.NewMem()}
	d := disk.New(cfs, nil)
	if err := d.Mkdir(testDir); err != nil {
		t.Fatal(err)
	}
	names := make([]base.FileName, n)
	for i := range n {
		data := fileBytes(i)
		names[i] = base.FileNameOf(base.DataFile, data)
		w, err := d.Create(filepath.Join(testDir, names[i].String()))
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return NewFiles(d, testDir, limit), cfs, names
}

func fileBytes(i int) []byte { return []byte(fmt.Sprintf("the bytes of the file %d", i)) }

// openRead opens the file i, and checks its bytes.
func openRead(f *Files, names []base.FileName, i int) (File, error) {
	h, err := f.Open(names[i])
	if err != nil {
		return File{}, err
	}
	want := fileBytes(i)
	got := make([]byte, len(want))
	if err := h.Reader().ReadAt(got, 0); err != nil {
		return File{}, errors.Join(err, h.Release())
	}
	if !bytes.Equal(got, want) {
		return File{}, errors.Join(fmt.Errorf("file %d has the wrong bytes", i), h.Release())
	}
	return h, nil
}

// use opens the file i, reads it, and releases it.
func use(t *testing.T, f *Files, names []base.FileName, i int) {
	t.Helper()
	h, err := openRead(f, names, i)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Release(); err != nil {
		t.Fatal(err)
	}
}

// checkCount checks that Files counts the files that are open.
func checkCount(t *testing.T, f *Files, cfs *countFS, want int) {
	t.Helper()
	if got, open := f.Count(), cfs.openNow(); got != want || open != want {
		t.Fatalf("Files counts %d open files, and %d are open, want %d", got, open, want)
	}
}

func TestFilesClosesTheLeastRecentlyUsedFileAboveTheLimit(t *testing.T) {
	f, cfs, names := newTestFiles(t, 3, 2)
	use(t, f, names, 0)
	use(t, f, names, 1)
	use(t, f, names, 0)
	checkCount(t, f, cfs, 2)
	use(t, f, names, 2)
	checkCount(t, f, cfs, 2)
	if !slices.Equal(cfs.closed, []string{names[1].String()}) {
		t.Fatalf("closed %v, want the least recently used file %s", cfs.closed, names[1])
	}
	use(t, f, names, 0)
	if len(cfs.opens) != 3 {
		t.Fatalf("%d opens, want 3: an open file is not opened again", len(cfs.opens))
	}
}

func TestAFileInUseStaysOpenAboveTheLimit(t *testing.T) {
	f, cfs, names := newTestFiles(t, 4, 2)
	var held []File
	for i := range 4 {
		h, err := openRead(f, names, i)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, h)
	}
	checkCount(t, f, cfs, 4)
	for i := range held {
		if err := held[i].Release(); err != nil {
			t.Fatal(err)
		}
	}
	checkCount(t, f, cfs, 2)
	if !slices.Equal(cfs.closed, []string{names[0].String(), names[1].String()}) {
		t.Fatalf("closed %v, want the first two files that readers released", cfs.closed)
	}
}

func TestReadersThatOpenOneFileCauseOneOpen(t *testing.T) {
	const n = 8
	f, cfs, names := newTestFiles(t, 1, 2)
	var waiting atomic.Int32
	cfs.hold = make(chan struct{})
	f.onWait = func(base.FileName) {
		if waiting.Add(1) == n-1 {
			close(cfs.hold)
		}
	}
	held := make([]File, n)
	err := testworkers.Start(n, func(i int) error {
		var err error
		held[i], err = openRead(f, names, 0)
		return err
	}).Wait()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfs.opens) != 1 {
		t.Fatalf("%d readers that open one file cause %d opens", n, len(cfs.opens))
	}
	for i := range held {
		if err := held[i].Release(); err != nil {
			t.Fatal(err)
		}
	}
	checkCount(t, f, cfs, 1)
}

func TestReadersThatOpenOneFileGetTheErrorOfTheOpen(t *testing.T) {
	const n = 8
	f, cfs, names := newTestFiles(t, 1, 2)
	var waiting atomic.Int32
	cfs.hold = make(chan struct{})
	cfs.failOpen = syscall.EIO
	f.onWait = func(base.FileName) {
		if waiting.Add(1) == n-1 {
			close(cfs.hold)
		}
	}
	errs := make([]error, n)
	err := testworkers.Start(n, func(i int) error {
		_, errs[i] = f.Open(names[0])
		return nil
	}).Wait()
	if err != nil {
		t.Fatal(err)
	}
	for i, err := range errs {
		if !errors.Is(err, diskerr.ErrDataCorrupted) || !errors.Is(err, syscall.EIO) {
			t.Fatalf("reader %d gets %v, want the marked error of the open", i, err)
		}
	}
	checkCount(t, f, cfs, 0)
	cfs.hold, cfs.failOpen = nil, nil
	use(t, f, names, 0)
	checkCount(t, f, cfs, 1)
}

func TestAnOpenThatPanicsIsNotKept(t *testing.T) {
	f, cfs, names := newTestFiles(t, 1, 2)
	cfs.panicOpen = true
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic of the open does not reach the reader")
			}
		}()
		_, _ = f.Open(names[0])
	}()
	cfs.panicOpen = false
	use(t, f, names, 0)
	checkCount(t, f, cfs, 1)
}

func TestAFailedCloseAboveTheLimitReachesTheReader(t *testing.T) {
	t.Run("in Open", func(t *testing.T) {
		f, cfs, names := newTestFiles(t, 2, 1)
		use(t, f, names, 0)
		cfs.failClose = syscall.EIO
		_, err := f.Open(names[1])
		if !errors.Is(err, diskerr.ErrDataCorrupted) || !errors.Is(err, syscall.EIO) {
			t.Fatalf("Open returns %v, want the marked error of the close", err)
		}
		checkCount(t, f, cfs, 1)
	})
	t.Run("in Release", func(t *testing.T) {
		f, cfs, names := newTestFiles(t, 2, 1)
		h0, err := openRead(f, names, 0)
		if err != nil {
			t.Fatal(err)
		}
		h1, err := openRead(f, names, 1)
		if err != nil {
			t.Fatal(err)
		}
		cfs.failClose = syscall.EIO
		err = h0.Release()
		if !errors.Is(err, diskerr.ErrDataCorrupted) || !errors.Is(err, syscall.EIO) {
			t.Fatalf("Release returns %v, want the marked error of the close", err)
		}
		checkCount(t, f, cfs, 1)
		cfs.failClose = nil
		if err := h1.Release(); err != nil {
			t.Fatal(err)
		}
		checkCount(t, f, cfs, 1)
	})
}

func TestEvictClosesTheFile(t *testing.T) {
	f, cfs, names := newTestFiles(t, 2, 4)
	use(t, f, names, 0)
	h1, err := openRead(f, names, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Evict(names[0]); err != nil {
		t.Fatal(err)
	}
	if err := f.Evict(names[1]); err != nil {
		t.Fatal(err)
	}
	checkCount(t, f, cfs, 1)
	if !bytes.Equal(readAll(t, h1), fileBytes(1)) {
		t.Fatal("an evicted file in use does not read")
	}
	if err := h1.Release(); err != nil {
		t.Fatal(err)
	}
	checkCount(t, f, cfs, 0)
	use(t, f, names, 1)
	if len(cfs.opens) != 3 {
		t.Fatalf("%d opens, want 3: an evicted file is opened again", len(cfs.opens))
	}
	if err := f.Evict(names[0]); err != nil {
		t.Fatal(err)
	}
}

func TestEvictReturnsTheErrorOfTheClose(t *testing.T) {
	f, cfs, names := newTestFiles(t, 1, 4)
	use(t, f, names, 0)
	cfs.failClose = syscall.EIO
	if err := f.Evict(names[0]); !errors.Is(err, diskerr.ErrDataCorrupted) {
		t.Fatalf("Evict returns %v, want the marked error of the close", err)
	}
	checkCount(t, f, cfs, 0)
}

func TestCloseClosesEveryFile(t *testing.T) {
	f, cfs, names := newTestFiles(t, 3, 4)
	use(t, f, names, 0)
	use(t, f, names, 1)
	h2, err := openRead(f, names, 2)
	if err != nil {
		t.Fatal(err)
	}
	cfs.failClose = syscall.EIO
	if err := f.Close(); !errors.Is(err, syscall.EIO) {
		t.Fatalf("Close returns %v, want the error of a close", err)
	}
	checkCount(t, f, cfs, 1)
	cfs.failClose = nil
	if err := h2.Release(); err != nil {
		t.Fatal(err)
	}
	checkCount(t, f, cfs, 0)
}

func TestASecondReleaseOfAFilePanics(t *testing.T) {
	f, _, names := newTestFiles(t, 1, 4)
	h, err := openRead(f, names, 0)
	if err != nil {
		t.Fatal(err)
	}
	other := h
	if err := h.Release(); err != nil {
		t.Fatal(err)
	}
	if err := h.Release(); err != nil { // the zero File
		t.Fatal(err)
	}
	defer func() {
		if v := recover(); v == nil || !strings.Contains(fmt.Sprint(v), "Release") {
			t.Fatalf("a Release of a copy of a released File: %v, want a panic", v)
		}
	}()
	_ = other.Release()
}

func readAll(t *testing.T, h File) []byte {
	t.Helper()
	b := make([]byte, h.Reader().Size())
	if err := h.Reader().ReadAt(b, 0); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFileReadersOnManyGoroutines(t *testing.T) {
	const files, limit = 12, 4
	f, cfs, names := newTestFiles(t, files, limit)
	err := testworkers.EachOn(8, 8, func(w int) error {
		r := rand.New(rand.NewPCG(uint64(w), 5))
		var held []File
		for range 500 {
			h, err := openRead(f, names, r.IntN(files))
			if err != nil {
				return err
			}
			held = append(held, h)
			if len(held) > 1 {
				if err := held[0].Release(); err != nil {
					return err
				}
				held = held[1:]
			}
		}
		for i := range held {
			if err := held[i].Release(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	checkCount(t, f, cfs, limit)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	checkCount(t, f, cfs, 0)
}

func TestFilePoolBoundsOpenFilesAcrossStores(t *testing.T) {
	const limit = 3
	pool := NewFilePool(limit)

	type storeEnv struct {
		dir   string
		cfs   *countFS
		d     *disk.FS
		files *Files
		names []base.FileName
		broke atomic.Bool
	}
	newStore := func(id uint32, dir string) *storeEnv {
		cfs := &countFS{FS: vfs.NewMem()}
		s := &storeEnv{dir: dir, cfs: cfs}
		s.d = disk.New(cfs, func(error) { s.broke.Store(true) })
		if err := s.d.Mkdir(dir); err != nil {
			t.Fatal(err)
		}
		s.names = make([]base.FileName, 3)
		for i := range s.names {
			data := fileBytes(i) // identical file contents and FileNames across stores
			s.names[i] = base.FileNameOf(base.DataFile, data)
			w, err := s.d.Create(filepath.Join(dir, s.names[i].String()))
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Write(data); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
		}
		s.files = pool.Attach(id, s.d, dir)
		return s
	}

	s1 := newStore(1, "s1")
	s2 := newStore(2, "s2")
	use(t, s1.files, s1.names, 0)
	use(t, s1.files, s1.names, 1)
	use(t, s2.files, s2.names, 0)
	if pool.Count() != 3 || s1.files.Count() != 2 || s2.files.Count() != 1 {
		t.Fatalf("counts = pool:%d s1:%d s2:%d, want 3, 2, 1", pool.Count(), s1.files.Count(), s2.files.Count())
	}

	// Opening on s2 must evict s1's oldest unused descriptor (s1.names[0]).
	use(t, s2.files, s2.names, 1)
	if pool.Count() != limit || s1.files.Count() != 1 || s2.files.Count() != 2 {
		t.Fatalf("after eviction counts = pool:%d s1:%d s2:%d, want 3, 1, 2", pool.Count(), s1.files.Count(), s2.files.Count())
	}
	if !slices.Equal(s1.cfs.closed, []string{s1.names[0].String()}) {
		t.Fatalf("s1 closed = %v, want [%s]", s1.cfs.closed, s1.names[0])
	}

	// Cross-store eviction close failure breaks only the evicted file's store.
	s1.cfs.failClose = syscall.EIO
	use(t, s2.files, s2.names, 2)
	if !s1.broke.Load() {
		t.Fatal("eviction close error did not break owning store s1")
	}
	if s2.broke.Load() || s2.d.Err() != nil {
		t.Fatalf("eviction close error of s1 broke sibling store s2: %v", s2.d.Err())
	}

	// Closing s1 releases its descriptors without closing s2's open files.
	s1.cfs.failClose = nil
	if err := s1.files.Close(); err != nil {
		t.Fatal(err)
	}
	if s1.files.Count() != 0 || pool.Count() != 3 || s2.files.Count() != 3 {
		t.Fatalf("after s1.Close counts = pool:%d s1:%d s2:%d, want 3, 0, 3", pool.Count(), s1.files.Count(), s2.files.Count())
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	if pool.Count() != 0 || s2.files.Count() != 0 {
		t.Fatalf("after pool.Close counts = pool:%d s2:%d, want 0, 0", pool.Count(), s2.files.Count())
	}
}
