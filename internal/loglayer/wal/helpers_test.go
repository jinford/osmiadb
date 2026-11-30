package wal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// dir is the WAL directory of the tests.
const dir = "/wal"

// waitLimit is the longest time that a test waits for the Log.
const waitLimit = 30 * time.Second

// errInjected is the error that hookFS gives to an operation that a test
// makes fail.
var errInjected = fmt.Errorf("the test makes the operation fail: %w", syscall.EIO)

func payload(i int) []byte { return fmt.Appendf(nil, "entry %d", i) }

func payloads(from, to int) [][]byte {
	var out [][]byte
	for i := from; i <= to; i++ {
		out = append(out, payload(i))
	}
	return out
}

func mustOpen(t *testing.T, fsys vfs.FS, opts Options) *Log {
	t.Helper()
	l, err := Open(fsys, dir, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil && !errors.Is(err, loglayer.ErrClosed) && !errors.Is(err, loglayer.ErrWriteFailed) {
			t.Errorf("Close: %v", err)
		}
	})
	return l
}

func mustClose(t *testing.T, l *Log) {
	t.Helper()
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func mustAppend(t *testing.T, l *Log, data []byte) statemachine.LSN {
	t.Helper()
	lsn, err := l.Append(t.Context(), data)
	if err != nil {
		t.Fatalf("Append(%q): %v", data, err)
	}
	return lsn
}

// appendCommitted appends each entry, and waits until it is committed. So
// each entry gets a frame of its own.
func appendCommitted(t *testing.T, l *Log, entries ...[]byte) {
	t.Helper()
	for _, data := range entries {
		lsn := mustAppend(t, l, data)
		if err := l.WaitCommitted(t.Context(), lsn); err != nil {
			t.Fatalf("WaitCommitted(%d): %v", lsn, err)
		}
	}
}

// segmentPath returns the path of the segment whose first entry has the LSN
// first.
func segmentPath(first statemachine.LSN) string {
	return filepath.Join(dir, segmentName(first))
}

// fileSize returns the size of the file at path.
func fileSize(t *testing.T, fsys vfs.FS, path string) int64 {
	t.Helper()
	info, err := fsys.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	return info.Size()
}

// change opens the file at path, and lets f change it.
func change(t *testing.T, fsys vfs.FS, path string, f func(vfs.File) error) {
	t.Helper()
	file, err := fsys.OpenReadWrite(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if err := f(file); err != nil {
		t.Fatalf("change %s: %v", path, err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

// writeFile makes the file at path with data.
func writeFile(fsys vfs.FS, path string, data []byte) error {
	f, err := fsys.Create(path)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return errors.Join(err, f.Close())
	}
	return f.Close()
}

// writeAt writes data at off of the file at path.
func writeAt(t *testing.T, fsys vfs.FS, path string, data []byte, off int64) {
	t.Helper()
	change(t, fsys, path, func(f vfs.File) error {
		_, err := f.WriteAt(data, off)
		return err
	})
}

// flip changes the byte at off of the file at path.
func flip(t *testing.T, fsys vfs.FS, path string, off int64) {
	t.Helper()
	b := []byte{0}
	change(t, fsys, path, func(f vfs.File) error {
		if _, err := f.ReadAt(b, off); err != nil {
			return err
		}
		b[0] ^= 0x5a
		_, err := f.WriteAt(b, off)
		return err
	})
}

// truncate changes the size of the file at path.
func truncate(t *testing.T, fsys vfs.FS, path string, size int64) {
	t.Helper()
	change(t, fsys, path, func(f vfs.File) error { return f.Truncate(size) })
}

// segments returns the names of the segments in the WAL directory.
func segments(t *testing.T, fsys vfs.FS) []string {
	t.Helper()
	names, err := fsys.List(dir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var out []string
	for _, n := range names {
		if _, ok := parseSegmentName(n); ok {
			out = append(out, n)
		}
	}
	return out
}

// frameCounts returns the number of entries of each frame of the segment at
// path.
func frameCounts(t *testing.T, fsys vfs.FS, path string) []int {
	t.Helper()
	data, err := vfs.ReadFile(fsys, path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var out []int
	for off := int64(segmentHeaderSize); off < int64(len(data)); {
		h, _, err := decodeFrame(data[off:])
		if err != nil {
			t.Fatalf("the frame at offset %d of %s: %v", off, path, err)
		}
		out = append(out, int(h.count))
		off += h.size()
	}
	return out
}

// collected is what a State Machine got from Run.
type collected struct {
	// snapshot is the snapshot that Run passed. Its LSN is 0 when Run passed
	// none.
	snapshot statemachine.Snapshot
	// entries are the entries after the snapshot, in LSN order.
	entries [][]byte
}

// collector is a State Machine that keeps what Run passes to it, and tells
// when it has the entries up to target.
type collector struct {
	// target and reached do not change, so a goroutine that waits reads them
	// without mu. reached is closed when the collector has the entries up to
	// target.
	target  statemachine.LSN
	reached chan struct{}

	mu      sync.Mutex
	got     collected
	applied statemachine.LSN
	// isReached reports whether reached is closed.
	isReached bool
}

func (c *collector) AppliedLSN() statemachine.LSN {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.applied
}

func (c *collector) Restore(s statemachine.Snapshot) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = collected{snapshot: statemachine.Snapshot{LSN: s.LSN, Data: bytes.Clone(s.Data)}}
	c.applied = s.LSN
	c.check()
	return nil
}

func (c *collector) Apply(lsn statemachine.LSN, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if lsn != c.applied+1 {
		return fmt.Errorf("the log passed the entry at LSN %d after the entry at LSN %d", lsn, c.applied)
	}
	c.got.entries = append(c.got.entries, bytes.Clone(data))
	c.applied = lsn
	c.check()
	return nil
}

func (c *collector) check() {
	if c.applied >= c.target && !c.isReached {
		close(c.reached)
		c.isReached = true
	}
}

// TestCollectorTellsATargetReachedBeforeTheWait checks that a wait for
// reached does not block when the collector got the entries up to its target
// before the wait started. Run can pass every entry before tryCollect starts
// to wait.
func TestCollectorTellsATargetReachedBeforeTheWait(t *testing.T) {
	c := &collector{target: 2, reached: make(chan struct{})}
	for lsn := statemachine.LSN(1); lsn <= 3; lsn++ {
		if err := c.Apply(lsn, payload(int(lsn))); err != nil {
			t.Fatalf("Apply(%d): %v", lsn, err)
		}
	}
	select {
	case <-c.reached:
	default:
		t.Fatal("the collector has the entries up to LSN 3 and its target is LSN 2, and a wait for reached that starts now blocks")
	}
}

// collect runs l with a new State Machine until it has every committed
// entry, and returns what it got.
func collect(t *testing.T, l *Log) collected {
	t.Helper()
	got, err := tryCollect(t, l)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return got
}

// tryCollect is collect, but it returns the error of Run.
func tryCollect(t *testing.T, l *Log) (collected, error) {
	t.Helper()
	c := &collector{target: l.CommittedLSN(), reached: make(chan struct{})}
	if c.target == 0 {
		return collected{}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- l.Run(ctx, c) }()
	select {
	case <-c.reached:
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			return collected{}, fmt.Errorf("Run returned %w after its context ended", err)
		}
	case err := <-done:
		return collected{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got, nil
}

// checkCollected fails the test when got is not the snapshot at snap with
// the data snapData, and then the entries.
func checkCollected(t *testing.T, got collected, snap statemachine.LSN, snapData []byte, entries [][]byte) {
	t.Helper()
	if got.snapshot.LSN != snap || !bytes.Equal(got.snapshot.Data, snapData) {
		t.Fatalf("the state machine got the snapshot at LSN %d with %q, want LSN %d with %q", got.snapshot.LSN, got.snapshot.Data, snap, snapData)
	}
	if len(got.entries) != len(entries) {
		t.Fatalf("the state machine got %d entries after the snapshot, want %d:\ngot  %q\nwant %q", len(got.entries), len(entries), got.entries, entries)
	}
	for i := range entries {
		if !bytes.Equal(got.entries[i], entries[i]) {
			t.Fatalf("entry %d after the snapshot is %q, want %q", i+1, got.entries[i], entries[i])
		}
	}
}

// The operations that hookFS lets a test see and fail.
const (
	opCreate   = "create"
	opRename   = "rename"
	opRemove   = "remove"
	opWrite    = "write"
	opTruncate = "truncate"
	opSync     = "sync"
	opRead     = "read"
	opSyncDir  = "syncdir"
)

// hookFS is a disk that calls hook before each operation of the list above.
// When hook returns an error, the operation does not run, and returns the
// error. path is the path that opened the file, for an operation on a file.
type hookFS struct {
	vfs.FS
	hook func(op, path string) error
}

func (h *hookFS) Create(name string) (vfs.File, error) {
	if err := h.hook(opCreate, name); err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return h.wrap(h.FS.Create(name))(name)
}

func (h *hookFS) Open(name string) (vfs.File, error) {
	return h.wrap(h.FS.Open(name))(name)
}

func (h *hookFS) OpenReadWrite(name string) (vfs.File, error) {
	return h.wrap(h.FS.OpenReadWrite(name))(name)
}

func (h *hookFS) wrap(f vfs.File, err error) func(string) (vfs.File, error) {
	return func(name string) (vfs.File, error) {
		if err != nil {
			return nil, err
		}
		return &hookFile{File: f, h: h, path: name}, nil
	}
}

func (h *hookFS) OpenDir(name string) (vfs.Dir, error) {
	d, err := h.FS.OpenDir(name)
	if err != nil {
		return nil, err
	}
	return &hookDir{Dir: d, h: h, path: name}, nil
}

func (h *hookFS) Rename(oldname, newname string) error {
	if err := h.hook(opRename, oldname); err != nil {
		return &fs.PathError{Op: "rename", Path: oldname, Err: err}
	}
	return h.FS.Rename(oldname, newname)
}

func (h *hookFS) Remove(name string) error {
	if err := h.hook(opRemove, name); err != nil {
		return &fs.PathError{Op: "remove", Path: name, Err: err}
	}
	return h.FS.Remove(name)
}

type hookFile struct {
	vfs.File
	h    *hookFS
	path string
}

func (f *hookFile) call(op string) error {
	if err := f.h.hook(op, f.path); err != nil {
		return &fs.PathError{Op: op, Path: f.path, Err: err}
	}
	return nil
}

func (f *hookFile) Read(p []byte) (int, error) {
	if err := f.call(opRead); err != nil {
		return 0, err
	}
	return f.File.Read(p)
}

func (f *hookFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.call(opRead); err != nil {
		return 0, err
	}
	return f.File.ReadAt(p, off)
}

func (f *hookFile) Write(p []byte) (int, error) {
	if err := f.call(opWrite); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

func (f *hookFile) WriteAt(p []byte, off int64) (int, error) {
	if err := f.call(opWrite); err != nil {
		return 0, err
	}
	return f.File.WriteAt(p, off)
}

func (f *hookFile) Truncate(size int64) error {
	if err := f.call(opTruncate); err != nil {
		return err
	}
	return f.File.Truncate(size)
}

func (f *hookFile) Sync() error {
	if err := f.call(opSync); err != nil {
		return err
	}
	return f.File.Sync()
}

type hookDir struct {
	vfs.Dir
	h    *hookFS
	path string
}

func (d *hookDir) Sync() error {
	if err := d.h.hook(opSyncDir, d.path); err != nil {
		return &fs.PathError{Op: "sync", Path: d.path, Err: err}
	}
	return d.Dir.Sync()
}

// faults makes an operation fail on the paths that match, while it is armed.
// Its hook is the hook of a hookFS.
type faults struct {
	mu    sync.Mutex
	op    string
	match func(path string) bool
}

func (f *faults) hook(op, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.match != nil && op == f.op && f.match(path) {
		return errInjected
	}
	return nil
}

// arm makes the operation op fail on the paths for which match reports true.
func (f *faults) arm(op string, match func(path string) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.op, f.match = op, match
}

// disarm lets every operation run.
func (f *faults) disarm() { f.arm("", nil) }

// isSegment reports whether path is a segment, or a segment that the Log
// did not rename yet.
func isSegment(path string) bool {
	base := filepath.Base(path)
	base, _ = strings.CutSuffix(base, tmpSuffix)
	_, ok := parseSegmentName(base)
	return ok
}

// isSnapshot reports whether path is the snapshot file, or the snapshot file
// that the Log did not rename yet.
func isSnapshot(path string) bool {
	base, _ := strings.CutSuffix(filepath.Base(path), tmpSuffix)
	return base == snapshotName
}

// anyPath reports true for every path.
func anyPath(string) bool { return true }
