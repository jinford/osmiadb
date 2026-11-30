package harness

import (
	"bufio"
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jinford/osmiadb/internal/vfs"
)

// A child process traces the writes, the truncates, and the syncs of the WAL
// segments on its disk. The WAL keeps each segment in a file whose name ends
// in .wal. It writes a new segment under a name that also ends in .tmp, and
// renames it before it writes the first frame. It writes the header of a
// segment at offset 0, and each frame with one write after the header. The
// harness reads the trace after the process ends: to find where a kill
// landed, to find the cut of a torn tail, and to find the committed frames.

// The operations of a traceLine.
const (
	traceWrite    = "write"
	traceSync     = "sync"
	traceTruncate = "truncate"
)

// traceLine is one line of a trace: an operation on a WAL segment that
// returned without an error.
type traceLine struct {
	Op string `json:"op"`
	// File is the name of the segment, without .tmp.
	File string `json:"file"`
	// Off is the offset of a write, and the new size of a truncate.
	Off int64 `json:"off,omitzero"`
	// Len is the number of bytes of a write.
	Len int64 `json:"len,omitzero"`
}

// frame reports whether l is the write of a frame.
func (l traceLine) frame() bool { return l.Op == traceWrite && l.Off > 0 }

// segmentName returns the name of the WAL segment at path, without .tmp, and
// reports whether path is a WAL segment.
func segmentName(path string) (string, bool) {
	name := strings.TrimSuffix(filepath.Base(path), ".tmp")
	return name, strings.HasSuffix(name, ".wal")
}

// tracer writes the trace of a disk. Its methods are safe for concurrent
// use.
type tracer struct {
	mu  sync.Mutex
	out io.Writer
	// err is the first error of a write to out.
	err error
	// frames is the number of frames that the trace has.
	frames int
	// syncs is the number of syncs of a segment after a frame.
	syncs int
	// pending says that a frame has no sync after it.
	pending bool
	// killAt, when it is not 0, is the number of the sync of a frame at
	// whose start kill runs.
	killAt int
	kill   func()
}

// line writes l to the trace, with one write.
func (t *tracer) line(l traceLine) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.write(l)
}

// write writes l to the trace. It runs with mu held.
func (t *tracer) write(l traceLine) {
	switch {
	case l.frame():
		t.frames++
		t.pending = true
	case l.Op == traceSync:
		t.pending = false
	}
	if t.err != nil {
		return
	}
	b, err := json.Marshal(l)
	if err == nil {
		_, err = t.out.Write(append(b, '\n'))
	}
	if err != nil {
		t.err = fmt.Errorf("write the trace of the disk: %w", err)
	}
}

// beforeSync runs before a sync of a WAL segment. It kills the process at the
// start of the sync of the frame number killAt.
func (t *tracer) beforeSync() {
	t.mu.Lock()
	if !t.pending {
		t.mu.Unlock()
		return
	}
	t.syncs++
	kill := t.killAt != 0 && t.syncs == t.killAt
	t.mu.Unlock()
	if kill {
		t.kill()
	}
}

// failed returns the first error of a write to the trace, or nil.
func (t *tracer) failed() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

// traceDisk is a disk that passes each operation to another disk, and traces
// the operations on the WAL segments.
type traceDisk struct {
	vfs.FS
	t *tracer
}

func (d traceDisk) wrap(name string, f vfs.File, err error) (vfs.File, error) {
	if err != nil {
		return nil, err
	}
	seg, ok := segmentName(name)
	if !ok {
		return f, nil
	}
	return &traceFile{File: f, t: d.t, name: seg}, nil
}

func (d traceDisk) Create(name string) (vfs.File, error) {
	f, err := d.FS.Create(name)
	return d.wrap(name, f, err)
}

func (d traceDisk) Open(name string) (vfs.File, error) {
	f, err := d.FS.Open(name)
	return d.wrap(name, f, err)
}

func (d traceDisk) OpenReadWrite(name string) (vfs.File, error) {
	f, err := d.FS.OpenReadWrite(name)
	return d.wrap(name, f, err)
}

// traceFile is an open WAL segment of a traceDisk.
type traceFile struct {
	vfs.File
	t    *tracer
	name string
}

func (f *traceFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	if err == nil {
		f.t.line(traceLine{Op: traceWrite, File: f.name, Off: off, Len: int64(n)})
	}
	return n, err
}

func (f *traceFile) Write(p []byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: errors.New("the trace of the disk takes only writes at an offset to a WAL segment")}
}

func (f *traceFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	if err == nil {
		f.t.line(traceLine{Op: traceTruncate, File: f.name, Off: size})
	}
	return err
}

func (f *traceFile) Sync() error {
	f.t.beforeSync()
	err := f.File.Sync()
	if err == nil {
		f.t.line(traceLine{Op: traceSync, File: f.name})
	}
	return err
}

// readTrace reads the trace in the file at path. A kill can end the trace in
// the middle of a line, so a last line without its end is not part of the
// trace.
func readTrace(path string) ([]traceLine, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the trace of the disk: %w", err)
	}
	data = data[:bytes.LastIndexByte(data, '\n')+1]
	var lines []traceLine
	s := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; s.Scan(); n++ {
		var l traceLine
		if err := json.Unmarshal(s.Bytes(), &l, json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("line %d of the trace of the disk %s is not a line of a trace: %w", n, path, err)
		}
		lines = append(lines, l)
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("read the trace of the disk: %w", err)
	}
	return lines, nil
}

// killedInGroupCommit reports whether a trace that a kill ended ends in the
// write of a frame with no sync after it: the kill landed after the write
// of the frame, and before its sync returned.
func killedInGroupCommit(trace []traceLine) bool {
	return len(trace) > 0 && trace[len(trace)-1].frame()
}

// cutTornTail reports whether the trace has a truncate of a WAL segment.
// The WAL truncates a segment only to cut its torn tail.
func cutTornTail(trace []traceLine) bool {
	for _, l := range trace {
		if l.Op == traceTruncate {
			return true
		}
	}
	return false
}

// frameWrite is the place of one frame in a WAL segment.
type frameWrite struct {
	File string
	Off  int64
	Len  int64
}

// frameWrites returns the frames that the trace wrote, in order.
func frameWrites(trace []traceLine) []frameWrite {
	var out []frameWrite
	for _, l := range trace {
		if l.frame() {
			out = append(out, frameWrite{File: l.File, Off: l.Off, Len: l.Len})
		}
	}
	return out
}
