package cache

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// openFile is a file that Files opened or opens.
type openFile struct {
	name base.FileName
	// done is closed when the open ends. r and err are its result.
	done chan struct{}
	r    *disk.Reader
	err  error
	// refs is the number of readers that use the file, and of the readers
	// that wait for its open.
	refs int
	// evicted says that the file left the map: it closes on its last
	// Release.
	evicted bool
	// prev and next link the files that no reader uses, from the most
	// recently used.
	prev, next *openFile
}

// Files keeps files open through a disk.FS, within a limit of the number of
// open files. It is safe for concurrent use.
type Files struct {
	fs  *disk.FS
	dir string
	max int

	mu    sync.Mutex
	files map[base.FileName]*openFile
	// unused lists the open files that no reader uses, from the most
	// recently used (head) to the least recently used (tail).
	head, tail *openFile
	// open is the number of open files.
	open int

	// onWait, when set, is called when a reader starts to wait for the open
	// of another reader. Only tests set it.
	onWait func(base.FileName)
}

// NewFiles returns a Files that opens the files of the directory dir of fsys,
// and keeps at most limit files open that no reader uses.
func NewFiles(fsys *disk.FS, dir string, limit int) *Files {
	return &Files{fs: fsys, dir: dir, max: max(limit, 0), files: map[base.FileName]*openFile{}}
}

// Count returns the number of open files. It is above the limit only while
// readers use more files than the limit.
func (f *Files) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open
}

// File is an open file that Files.Open returned. The zero File holds no
// file.
type File struct {
	f  *Files
	of *openFile
}

// Reader returns the reader of the file. Many goroutines may call its ReadAt
// at the same time. The caller must not close it, and must not use it after
// Release.
func (h *File) Reader() *disk.Reader { return h.of.r }

// Release tells Files that the reader no longer reads the file, and makes h
// the zero File. When the file is then unused and more files are open than
// the limit, or the file was evicted, Release closes it, and returns the
// error of the close. Release of the zero File does nothing.
func (h *File) Release() error {
	f, of := h.f, h.of
	*h = File{}
	if f == nil {
		return nil
	}
	f.mu.Lock()
	if of.refs <= 0 {
		f.mu.Unlock()
		panic("cache: Release of a file that the File no longer holds")
	}
	of.refs--
	if of.refs > 0 {
		f.mu.Unlock()
		return nil
	}
	if of.evicted {
		f.open--
		f.mu.Unlock()
		return of.r.Close()
	}
	f.pushHead(of)
	toClose := f.trim()
	f.mu.Unlock()
	return closeAll(toClose)
}

// Open returns the open file of name. When the file is not open, Open opens
// it in the goroutine of the caller. When another reader opens the same file,
// Open waits for that open, and returns its file or its error. An error of
// the open is not kept: the next Open of the name opens the file again.
func (f *Files) Open(name base.FileName) (File, error) {
	f.mu.Lock()
	if of := f.files[name]; of != nil {
		if of.r != nil {
			if of.refs == 0 {
				f.unlink(of)
			}
			of.refs++
			f.mu.Unlock()
			return File{f: f, of: of}, nil
		}
		of.refs++
		onWait := f.onWait
		f.mu.Unlock()
		if onWait != nil {
			onWait(name)
		}
		<-of.done
		if of.err != nil {
			return File{}, of.err
		}
		return File{f: f, of: of}, nil
	}
	of := &openFile{name: name, done: make(chan struct{}), refs: 1}
	f.files[name] = of
	f.mu.Unlock()

	returned := false
	defer func() {
		if returned {
			return
		}
		// The open panicked. The readers that wait get an error, and the
		// panic goes on in this goroutine.
		f.mu.Lock()
		f.forget(of)
		of.err = fmt.Errorf("cache: the open of the file %s panicked", name)
		f.mu.Unlock()
		close(of.done)
	}()
	r, err := f.fs.Open(filepath.Join(f.dir, name.String()))
	returned = true

	f.mu.Lock()
	if err != nil {
		f.forget(of)
		of.err = err
		f.mu.Unlock()
		close(of.done)
		return File{}, err
	}
	of.r = r
	f.open++
	toClose := f.trim()
	f.mu.Unlock()
	close(of.done)
	if cerr := closeAll(toClose); cerr != nil {
		// The failed close broke the disk.FS. A close in Release returns
		// its first error too.
		h := File{f: f, of: of}
		if rerr := h.Release(); rerr != nil {
			return File{}, rerr
		}
		return File{}, cerr
	}
	return File{f: f, of: of}, nil
}

// Evict closes the file of name, so that a later Open opens it again. When
// readers use the file, or wait for its open, it closes on the last Release.
// Evict returns the error of the close.
func (f *Files) Evict(name base.FileName) error {
	f.mu.Lock()
	of := f.files[name]
	if of == nil {
		f.mu.Unlock()
		return nil
	}
	f.forget(of)
	if of.refs > 0 {
		f.mu.Unlock()
		return nil
	}
	f.unlink(of)
	f.open--
	f.mu.Unlock()
	return of.r.Close()
}

// Close closes the files that no reader uses, and evicts the others, so that
// they close on their last Release. It returns the first error of a close.
func (f *Files) Close() error {
	f.mu.Lock()
	var toClose []*disk.Reader
	for of := f.head; of != nil; of = f.head {
		f.unlink(of)
		f.forget(of)
		f.open--
		toClose = append(toClose, of.r)
	}
	for _, of := range f.files {
		f.forget(of)
	}
	f.mu.Unlock()
	return closeAll(toClose)
}

// forget takes of out of the map, so that it closes on its last Release.
func (f *Files) forget(of *openFile) {
	if f.files[of.name] == of {
		delete(f.files, of.name)
	}
	of.evicted = true
}

// trim takes the least recently used files out while more files are open
// than the limit, and returns their readers, which the caller closes after
// it lets go of the lock.
func (f *Files) trim() []*disk.Reader {
	var toClose []*disk.Reader
	for f.open > f.max && f.tail != nil {
		of := f.tail
		f.unlink(of)
		f.forget(of)
		f.open--
		toClose = append(toClose, of.r)
	}
	return toClose
}

// closeAll closes each reader, and returns the first error.
func closeAll(rs []*disk.Reader) error {
	var first error
	for _, r := range rs {
		if err := r.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (f *Files) pushHead(of *openFile) {
	of.prev, of.next = nil, f.head
	if f.head != nil {
		f.head.prev = of
	} else {
		f.tail = of
	}
	f.head = of
}

func (f *Files) unlink(of *openFile) {
	if of.prev != nil {
		of.prev.next = of.next
	} else {
		f.head = of.next
	}
	if of.next != nil {
		of.next.prev = of.prev
	} else {
		f.tail = of.prev
	}
	of.prev, of.next = nil, nil
}
