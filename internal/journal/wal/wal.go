// Package wal is the Journal of the single-node configuration. It keeps the
// entries in a write-ahead log (WAL) in a directory of a vfs.FS.
//
// The WAL is a list of segment files. The Log appends to the last segment,
// and starts a new segment when the last one reaches the segment size. The
// Log gathers the entries that arrive while it writes into a group. It
// writes each group as one frame, with one write at the end of the segment,
// and then syncs the segment. The entries of the group are committed when the
// sync returns. A CRC32C checksum covers each frame.
//
// The Log writes the next frame only after the sync of the frame before it.
// So a crash can leave only the last frame of the last segment written in
// part, and Open cuts that frame. Open and Run report any other data that
// fails a check as corrupted.
//
// The Log keeps no copy of the state. Checkpointed closes the last segment
// when the checkpoint holds an entry of it: the writer appends the next frame
// to a new segment. Then Checkpointed removes every segment, other than the
// last, whose entries are all in the checkpoint. So a WAL that gets no entry
// after a checkpoint keeps none of the entries of the checkpoint, and a
// segment leaves the WAL at the first checkpoint that holds all its entries,
// whatever its size. The last segment can hold entries after the checkpoint,
// because an entry commits before the State Machine applies it, and a
// checkpoint holds only the applied entries. The checkpoint closes that
// segment all the same, so that the next checkpoint, which holds those
// entries, removes it. With checkpoints at most a time T apart while entries
// come, every segment leaves the WAL at most 2T after the apply of any of its
// entries: the first checkpoint after that apply closes the segment, and the
// next one holds all its entries, because they were all committed before the
// first one.
//
// The errors of a failed write or sync have journal.ErrWriteFailed in their
// chain. The errors of committed data that the Log could not read correctly
// have journal.ErrDataCorrupted in their chain. After a failed write, the Log
// takes no entry and commits no entry.
package wal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/journal"
	"github.com/osmiadb/osmia/internal/testkit/testport"
)

const (
	// defaultSegmentSize is the segment size when Options does not set it.
	defaultSegmentSize = 64 << 20
	// smallSegmentSize is the segment size when Options does not set it,
	// with the small thresholds of the test-only build.
	smallSegmentSize = 4 << 10
	// maxEntrySize is the largest entry that Append takes. It leaves room
	// for the frame in the uint32 size of a payload.
	maxEntrySize = 1 << 30
	// maxGroupSize is the size of the payload at which a group takes no
	// more entries. A group of one entry can be larger.
	maxGroupSize = 16 << 20
	// readSize is about the size of the frames that Run reads at once.
	readSize = 1 << 20
)

// Options are the settings of a Log. The zero value holds the defaults.
type Options struct {
	// SegmentSize is the size in bytes at which the Log starts a new
	// segment. A segment holds at least one frame, so a segment can grow
	// past this size by one frame. 0 means 64 MiB.
	SegmentSize int64

	// maxEntry is the largest entry that Append takes. 0 means
	// maxEntrySize.
	maxEntry int
	// maxGroup is the size of the payload at which a group takes no more
	// entries. 0 means maxGroupSize.
	maxGroup int
}

// Log is the Journal of the single-node configuration. The zero value is
// not usable. Call Open.
type Log struct {
	fsys        vfs.FS
	dir         string
	segmentSize int64
	maxEntry    int
	maxGroup    int
	lock        io.Closer

	// checkpointMu lets one Checkpointed run at a time, and lets Close wait
	// for it.
	checkpointMu sync.Mutex
	// readMu keeps Checkpointed from removing a segment while Run reads it.
	// Run holds it for reading while it reads a segment.
	readMu sync.RWMutex

	mu sync.Mutex
	// changed is closed, and replaced by a new channel, when entries
	// commit, when a write fails, and at Close.
	changed chan struct{}
	closed  bool
	running bool
	// failed is the error of the write that failed. After it, the Log takes
	// no entry.
	failed error
	// next is the LSN that the next Append gives.
	next logentry.LSN
	// committed is the LSN of the last committed entry.
	committed logentry.LSN
	// checkpointed is the LSN of the last checkpoint that Checkpointed got
	// since Open, or 0.
	checkpointed logentry.LSN
	// segments are the segments in LSN order. The last one is the segment
	// that the writer appends to.
	segments []*segment
	// pending holds the groups that Append filled and the writer did not
	// take yet, in LSN order.
	pending []*group
	// closeAt is the LSN of the checkpoint at which Checkpointed waits for
	// the writer to close the last segment, or 0. closeDone receives the
	// result of the close. One Checkpointed runs at a time, so one close
	// waits at most.
	closeAt   logentry.LSN
	closeDone chan error

	// wake tells the writer that a group or Close is waiting.
	wake chan struct{}
	// writerDone is closed when the writer returns.
	writerDone chan struct{}
	// file is the last segment, open for writing. Only the writer uses it
	// while it runs.
	file vfs.File
}

var _ journal.Log = (*Log)(nil)

// segment is one segment file. mu of the Log guards end and last of the last
// segment, which the writer changes.
type segment struct {
	path  string
	first logentry.LSN
	// start is the offset of the first frame.
	start int64
	// end is the end of the last committed frame.
	end int64
	// last is the LSN of the last committed entry, or first - 1 when the
	// segment has no frame.
	last logentry.LSN
}

// group is the entries that the Log writes with one write.
type group struct {
	first logentry.LSN
	count int
	// buf holds frameHeaderSize bytes for the frame header, and then the
	// payload.
	buf []byte
}

// writeFailed marks err as a failed write or sync.
func writeFailed(err error) error { return diskerr.WriteFailed(err) }

// corrupted marks err as committed data that could not be read correctly.
func corrupted(err error) error { return diskerr.Corrupted(err) }

// Open opens the WAL in the directory dir of fsys, and recovers its entries.
// It makes the directory when it does not exist. Its parent
// must exist. It cuts the torn tail that a crash left at the end of the last
// segment. The Log holds a lock on the directory until Close.
func Open(fsys vfs.FS, dir string, opts Options) (*Log, error) {
	l := &Log{
		fsys:        fsys,
		dir:         dir,
		segmentSize: opts.SegmentSize,
		maxEntry:    opts.maxEntry,
		maxGroup:    opts.maxGroup,
		changed:     make(chan struct{}),
		wake:        make(chan struct{}, 1),
		closeDone:   make(chan error, 1),
		writerDone:  make(chan struct{}),
	}
	if l.segmentSize <= 0 {
		l.segmentSize = testport.Threshold(defaultSegmentSize, smallSegmentSize)
	}
	if l.maxEntry <= 0 {
		l.maxEntry = maxEntrySize
	}
	if l.maxGroup <= 0 {
		l.maxGroup = maxGroupSize
	}
	if err := makeDir(fsys, dir); err != nil {
		return nil, err
	}
	lock, err := fsys.Lock(filepath.Join(dir, lockName))
	if err != nil {
		return nil, fmt.Errorf("lock the WAL directory %s: %w", dir, err)
	}
	l.lock = lock
	if err := l.recover(); err != nil {
		if l.file != nil {
			if cerr := l.file.Close(); cerr != nil {
				err = errors.Join(err, fmt.Errorf("close the last WAL segment: %w", cerr))
			}
		}
		if cerr := lock.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("unlock the WAL directory %s: %w", dir, cerr))
		}
		return nil, fmt.Errorf("open the WAL in %s: %w", dir, err)
	}
	go l.write()
	return l, nil
}

// makeDir makes the directory dir when it does not exist, and makes its name
// durable.
func makeDir(fsys vfs.FS, dir string) error {
	info, err := fsys.Stat(dir)
	switch {
	case err == nil && !info.IsDir():
		return fmt.Errorf("open the WAL directory %s: a file that is not a directory has this name", dir)
	case err == nil:
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("open the WAL directory %s: %w", dir, err)
	}
	if err := fsys.Mkdir(dir); err != nil {
		return fmt.Errorf("make the WAL directory %s: %w", dir, err)
	}
	return syncDir(fsys, filepath.Dir(dir))
}

// syncDir makes the names in the directory dir durable.
func syncDir(fsys vfs.FS, dir string) error {
	d, err := fsys.OpenDir(dir)
	if err != nil {
		return writeFailed(fmt.Errorf("open the directory %s to sync it: %w", dir, err))
	}
	serr := d.Sync()
	cerr := d.Close()
	if serr != nil {
		return writeFailed(fmt.Errorf("sync the directory %s: %w", dir, serr))
	}
	if cerr != nil {
		return writeFailed(fmt.Errorf("close the directory %s after its sync: %w", dir, cerr))
	}
	return nil
}

func (l *Log) segmentPath(first logentry.LSN) string {
	return filepath.Join(l.dir, segmentName(first))
}

// notify wakes the calls that wait for a change. l.mu must be held.
func (l *Log) notify() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// wakeWriter tells the writer that something waits for it.
func (l *Log) wakeWriter() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Append gives the entry the next LSN, and passes it to the writer.
func (l *Log) Append(ctx context.Context, data []byte) (logentry.LSN, error) {
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("append an entry: %w", err)
	}
	if len(data) > l.maxEntry {
		return 0, fmt.Errorf("append an entry of %d bytes: the WAL takes entries of at most %d bytes", len(data), l.maxEntry)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
		return 0, journal.ErrClosed
	case l.failed != nil:
		return 0, fmt.Errorf("append an entry: %w", l.failed)
	}
	lsn := l.next
	l.next++
	var g *group
	if n := len(l.pending); n > 0 {
		g = l.pending[n-1]
	}
	if g == nil || len(g.buf)-frameHeaderSize+entryHeaderSize+len(data) > l.maxGroup {
		g = &group{first: lsn, buf: make([]byte, frameHeaderSize, frameHeaderSize+entryHeaderSize+len(data))}
		l.pending = append(l.pending, g)
	}
	g.buf = appendEntry(g.buf, data)
	g.count++
	l.wakeWriter()
	return lsn, nil
}

// WaitCommitted waits until the sync after the write of the entry returns.
func (l *Log) WaitCommitted(ctx context.Context, lsn logentry.LSN) error {
	l.mu.Lock()
	for {
		switch {
		case l.closed:
			l.mu.Unlock()
			return journal.ErrClosed
		case lsn == 0 || lsn >= l.next:
			last := l.next - 1
			l.mu.Unlock()
			return fmt.Errorf("wait for the commit of the entry at LSN %d: no entry has this LSN, and the last LSN is %d", lsn, last)
		case lsn <= l.committed:
			l.mu.Unlock()
			return nil
		case l.failed != nil:
			err := l.failed
			l.mu.Unlock()
			return fmt.Errorf("wait for the commit of the entry at LSN %d: %w", lsn, err)
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the commit of the entry at LSN %d: %w", lsn, ctx.Err())
		case <-changed:
		}
		l.mu.Lock()
	}
}

// CommittedLSN returns the LSN of the last entry whose sync returned.
func (l *Log) CommittedLSN() logentry.LSN {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.committed
}

// write is the writer. It writes the groups in LSN order, each with one write
// and one sync, until Close, or until a write fails. After Close, it writes
// the groups that wait, and then returns. It closes the last segment that a
// checkpoint asks it to close before it writes the next group, so that the
// group goes to the new segment.
func (l *Log) write() {
	defer close(l.writerDone)
	for {
		l.mu.Lock()
		if at := l.closeAt; at != 0 {
			l.closeAt = 0
			seg := l.segments[len(l.segments)-1]
			l.mu.Unlock()
			err := l.closeLast(seg, at)
			if err != nil {
				l.fail(err)
			}
			l.closeDone <- err
			if err != nil {
				return
			}
			continue
		}
		if len(l.pending) == 0 {
			closed := l.closed
			l.mu.Unlock()
			if closed {
				return
			}
			<-l.wake
			continue
		}
		g := l.pending[0]
		l.pending[0] = nil
		l.pending = l.pending[1:]
		seg := l.segments[len(l.segments)-1]
		full := seg.last >= seg.first && seg.end >= l.segmentSize
		l.mu.Unlock()

		if full {
			var err error
			if seg, err = l.startSegment(g.first); err != nil {
				l.fail(err)
				return
			}
			testport.Scene(sceneSegmentStarted)
		}
		sealFrame(g.buf, g.first, g.count)
		if err := l.writeFrame(seg, g.buf); err != nil {
			l.fail(err)
			return
		}
		l.mu.Lock()
		seg.end += int64(len(g.buf))
		seg.last = g.first + logentry.LSN(g.count) - 1
		l.committed = seg.last
		l.notify()
		l.mu.Unlock()
	}
}

// closeLast closes the last segment seg when it holds the entry at lsn or an
// entry before it, so that the writer appends the next frame to a new
// segment. lsn is committed, so seg then holds committed entries, and the new
// segment starts after the last of them. Only the writer calls it.
func (l *Log) closeLast(seg *segment, lsn logentry.LSN) error {
	if seg.first > lsn {
		return nil
	}
	_, err := l.startSegment(seg.last + 1)
	return err
}

// sceneSegmentStarted is the scene of a new segment that the writer starts,
// because the last segment reached the segment size.
const sceneSegmentStarted = "wal_segment_started"

// The defect switches of the WAL. Each one makes the writer commit a group
// whose frame is not durable.
const (
	// defectCommitWithoutFsync makes the writer commit each group after the
	// write of its frame, without the sync of the segment. A crash that
	// loses what is not durable then loses committed entries.
	defectCommitWithoutFsync = "commit_without_fsync"
	// defectIgnoreFailedFsync makes the writer ignore a failed sync of the
	// segment after the write of a frame, and commit the group. So the
	// process does not stop after the failed sync.
	defectIgnoreFailedFsync = "ignore_failed_fsync"
)

// writeFrame appends the frame to the last segment seg with one write, and
// syncs the segment. Only the writer calls it, so seg.end does not change
// while it runs.
func (l *Log) writeFrame(seg *segment, frame []byte) error {
	if _, err := l.file.WriteAt(frame, seg.end); err != nil {
		return writeFailed(fmt.Errorf("write a frame of %d bytes at offset %d of the WAL segment %s: %w", len(frame), seg.end, seg.path, err))
	}
	if testport.Enabled && testport.Defect(defectCommitWithoutFsync) {
		return nil
	}
	if err := l.file.Sync(); err != nil {
		if testport.Enabled && testport.Defect(defectIgnoreFailedFsync) {
			return nil
		}
		return writeFailed(fmt.Errorf("sync the WAL segment %s: %w", seg.path, err))
	}
	return nil
}

// fail stops the writer for good after the write that failed with err. A
// close of the last segment that waits gets err.
func (l *Log) fail(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failed = err
	l.pending = nil
	if l.closeAt != 0 {
		l.closeAt = 0
		l.closeDone <- err
	}
	l.notify()
}

// startSegment makes a new last segment whose first entry has the LSN first,
// and makes the writer append to it.
func (l *Log) startSegment(first logentry.LSN) (*segment, error) {
	seg, f, err := l.createSegment(first)
	if err != nil {
		return nil, err
	}
	old := l.file
	l.file = f
	l.mu.Lock()
	l.segments = append(l.segments, seg)
	l.mu.Unlock()
	if err := old.Close(); err != nil {
		return nil, writeFailed(fmt.Errorf("close the WAL segment before %s: %w", seg.path, err))
	}
	return seg, nil
}

// createSegment makes the segment file whose first entry has the LSN first,
// with its header, and opens it for writing. The segment is durable under
// its name before createSegment returns.
func (l *Log) createSegment(first logentry.LSN) (*segment, vfs.File, error) {
	path := l.segmentPath(first)
	tmp := path + tmpSuffix
	f, err := l.fsys.Create(tmp)
	if err != nil {
		return nil, nil, writeFailed(fmt.Errorf("create the WAL segment %s: %w", tmp, err))
	}
	fail := func(err error) (*segment, vfs.File, error) {
		if cerr := f.Close(); cerr != nil {
			err = errors.Join(err, writeFailed(fmt.Errorf("close the WAL segment %s: %w", tmp, cerr)))
		}
		return nil, nil, err
	}
	header := encodeSegmentHeader(first)
	if _, err := f.WriteAt(header, 0); err != nil {
		return fail(writeFailed(fmt.Errorf("write the header of the WAL segment %s: %w", tmp, err)))
	}
	if err := f.Sync(); err != nil {
		return fail(writeFailed(fmt.Errorf("sync the WAL segment %s: %w", tmp, err)))
	}
	if err := l.fsys.Rename(tmp, path); err != nil {
		return fail(writeFailed(fmt.Errorf("rename the WAL segment %s: %w", tmp, err)))
	}
	if err := syncDir(l.fsys, l.dir); err != nil {
		return fail(err)
	}
	size := int64(len(header))
	return &segment{path: path, first: first, start: size, end: size, last: first - 1}, f, nil
}

// errRunning is the error of a second Run while one runs.
var errRunning = errors.New("the log layer passes entries to a state machine already, and passes them to one state machine at a time")

// Run passes the committed entries to sm. It reads them from the segments.
// After a failed write, it passes the entries that were committed before
// the failure, and then returns the error of the failed write, because no
// later entry commits. So the failure reaches the owner of Run also when no
// caller waits for the commit of an entry.
func (l *Log) Run(ctx context.Context, sm journal.StateMachine) error {
	l.mu.Lock()
	switch {
	case l.closed:
		l.mu.Unlock()
		return journal.ErrClosed
	case l.running:
		l.mu.Unlock()
		return errRunning
	}
	l.running = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.running = false
		l.mu.Unlock()
	}()

	next := sm.AppliedLSN() + 1
	var c cursor
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return journal.ErrClosed
		}
		if next > l.committed+1 {
			committed := l.committed
			l.mu.Unlock()
			return fmt.Errorf("pass entries to the state machine: the state machine applied up to LSN %d, after the last committed LSN %d", next-1, committed)
		}
		if first := l.segments[0].first; next < first {
			l.mu.Unlock()
			return dropped(next, first)
		}
		if next > l.committed {
			if err := l.failed; err != nil {
				l.mu.Unlock()
				return fmt.Errorf("pass the entry at LSN %d to the state machine: the WAL commits no entry after LSN %d: %w", next, next-1, err)
			}
			changed := l.changed
			l.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-changed:
			}
			continue
		}
		l.mu.Unlock()
		entries, err := l.read(&c, next)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := sm.Apply(e.lsn, e.data); err != nil {
				return fmt.Errorf("pass the entry at LSN %d to the state machine: %w", e.lsn, err)
			}
			next = e.lsn + 1
		}
	}
}

// cursor is where Run reads next: the frame at offset off of the segment at
// path, whose first entry has the LSN lsn.
type cursor struct {
	path string
	off  int64
	lsn  logentry.LSN
}

// entry is a committed entry that Run read.
type entry struct {
	lsn  logentry.LSN
	data []byte
}

// dropped returns the error of a Run that needs the entry at next, when the
// first segment starts at first, after next. Checkpointed removed the entry,
// so a checkpoint holds it, and the state that starts before it lost what
// the checkpoint made durable.
func dropped(next, first logentry.LSN) error {
	return corrupted(fmt.Errorf("pass the entry at LSN %d to the state machine: the WAL starts at LSN %d, because a checkpoint at LSN %d or after holds the entries before it, and the state is at LSN %d", next, first, first-1, next-1))
}

// read reads committed entries from LSN next on, from the segment that holds
// next, up to about readSize bytes of frames. next must be committed.
func (l *Log) read(c *cursor, next logentry.LSN) ([]entry, error) {
	l.readMu.RLock()
	defer l.readMu.RUnlock()
	l.mu.Lock()
	i := sort.Search(len(l.segments), func(i int) bool { return l.segments[i].first > next }) - 1
	if i < 0 {
		first := l.segments[0].first
		l.mu.Unlock()
		return nil, dropped(next, first)
	}
	seg := *l.segments[i]
	l.mu.Unlock()

	if c.path != seg.path || c.lsn > next {
		*c = cursor{path: seg.path, off: seg.start, lsn: seg.first}
	}
	f, err := l.fsys.Open(seg.path)
	if err != nil {
		return nil, corrupted(fmt.Errorf("read the entry at LSN %d: %w", next, err))
	}
	entries, err := readFrames(f, c, next, seg)
	if cerr := f.Close(); cerr != nil && err == nil {
		err = corrupted(fmt.Errorf("close the WAL segment %s after a read: %w", seg.path, cerr))
	}
	return entries, err
}

// readFrames reads the frames of the segment seg from the cursor c up to the
// end of the committed frames, or up to about readSize bytes, and returns
// their entries from LSN next on. It moves c past the frames that it read.
func readFrames(f vfs.File, c *cursor, next logentry.LSN, seg segment) ([]entry, error) {
	var out []entry
	header := make([]byte, frameHeaderSize)
	for read := int64(0); c.off < seg.end && read < readSize; {
		where := func(err error) error {
			return corrupted(fmt.Errorf("read the frame at offset %d of the WAL segment %s: %w", c.off, seg.path, err))
		}
		if err := readAt(f, header, c.off); err != nil {
			return nil, where(err)
		}
		h, err := decodeFrameHeader(header)
		if err != nil {
			return nil, where(err)
		}
		switch size := h.size(); {
		case h.first != c.lsn:
			return nil, where(fmt.Errorf("the frame starts at LSN %d, and the frame before it ends at LSN %d", h.first, c.lsn-1))
		case c.off+size > seg.end:
			return nil, where(fmt.Errorf("the frame has %d bytes, and the committed frames of the segment end %d bytes after its start", size, seg.end-c.off))
		case h.last() < next:
			// The frame holds only entries before next.
		default:
			buf := make([]byte, size)
			if err := readAt(f, buf, c.off); err != nil {
				return nil, where(err)
			}
			_, entries, err := decodeFrame(buf)
			if err != nil {
				return nil, where(err)
			}
			for j, data := range entries {
				if lsn := h.first + logentry.LSN(j); lsn >= next {
					out = append(out, entry{lsn: lsn, data: data})
				}
			}
			read += size
		}
		c.off += h.size()
		c.lsn = h.last() + 1
	}
	return out, nil
}

// readAt reads len(p) bytes at off.
func readAt(f vfs.File, p []byte, off int64) error {
	n, err := f.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return fmt.Errorf("the file ends %d bytes after offset %d, before the %d bytes to read", n, off, len(p))
	}
	return err
}

// Checkpointed closes the last segment when it holds the entry at lsn or an
// entry before it, and waits until the writer closed it. Then it removes the
// segments whose entries are all at lsn or before it, except the last
// segment. It removes them one at a time, the oldest first, and syncs the
// directory after each removal, so a crash leaves no gap between the
// segments.
func (l *Log) Checkpointed(lsn logentry.LSN) error {
	l.checkpointMu.Lock()
	defer l.checkpointMu.Unlock()
	l.mu.Lock()
	switch {
	case l.closed:
		l.mu.Unlock()
		return journal.ErrClosed
	case lsn > l.committed:
		committed := l.committed
		l.mu.Unlock()
		return fmt.Errorf("drop the entries of the checkpoint at LSN %d: the last committed LSN is %d, and a checkpoint cannot be after it", lsn, committed)
	case lsn <= l.checkpointed:
		l.mu.Unlock()
		return nil
	case l.failed != nil:
		err := l.failed
		l.mu.Unlock()
		return fmt.Errorf("drop the entries of the checkpoint at LSN %d: %w", lsn, err)
	}
	l.checkpointed = lsn
	closing := l.segments[len(l.segments)-1].first <= lsn
	if closing {
		l.closeAt = lsn
		l.wakeWriter()
	}
	l.mu.Unlock()
	if closing {
		if err := <-l.closeDone; err != nil {
			return fmt.Errorf("close the last WAL segment at the checkpoint at LSN %d: %w", lsn, err)
		}
	}
	for {
		l.readMu.Lock()
		l.mu.Lock()
		if len(l.segments) < 2 || l.segments[0].last > lsn {
			l.mu.Unlock()
			l.readMu.Unlock()
			return nil
		}
		seg := l.segments[0]
		l.segments = slices.Clone(l.segments[1:])
		l.mu.Unlock()
		l.readMu.Unlock()
		if err := l.fsys.Remove(seg.path); err != nil {
			return writeFailed(fmt.Errorf("remove the WAL segment %s after the checkpoint at LSN %d: %w", seg.path, lsn, err))
		}
		if err := syncDir(l.fsys, l.dir); err != nil {
			return err
		}
	}
}

// Close stops taking entries, waits until the writer wrote the entries that
// it took, and closes the files. It returns the error of a write that failed,
// because then the Log did not write every entry that it took.
func (l *Log) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return journal.ErrClosed
	}
	l.closed = true
	l.notify()
	l.mu.Unlock()
	l.wakeWriter()
	<-l.writerDone
	// Wait for a Checkpointed that runs.
	l.checkpointMu.Lock()
	defer l.checkpointMu.Unlock()

	l.mu.Lock()
	err := l.failed
	l.mu.Unlock()
	if cerr := l.file.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("close the last WAL segment: %w", cerr))
	}
	if cerr := l.lock.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("unlock the WAL directory %s: %w", l.dir, cerr))
	}
	return err
}
