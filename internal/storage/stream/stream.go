// Package stream is the Stream layer. It keeps the events of each stream in
// append-only segment files on an internal/vfs FS.
//
// The data in the directory of a Store has this shape:
//
//	<dir>/<stream>/<first>.seg
//
// <stream> is the ID of a stream, and <first> is the position of the first
// event of the segment. Both are decimal numbers of 20 digits, so that the
// names sort in the order of the numbers. The segments of a stream follow one
// another: each starts at the position after the last event of the one
// before, and the first starts at position 0. Only the last segment of a
// stream gets new events.
//
// A segment is a list of records, one for each event:
//
//	length   8 bytes, big endian: the length of the event
//	checksum 4 bytes, big endian: the CRC-32C of length and the event
//	event    the bytes of the event
//
// A write to a segment is durable only after Sync.
//
// The errors of the disk have a mark: a write or a sync that fails has
// diskerr.ErrWriteFailed, and a segment that the Store cannot read correctly
// has diskerr.ErrDataCorrupted. A read with an I/O error, a checksum that
// does not match, and a segment that does not hold whole events are
// corrupted data.
package stream

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// DefaultSegmentSize is the size at which a segment ends, when Options does
// not give one.
const DefaultSegmentSize = 64 << 20

// smallSegmentSize is the size at which a segment ends, when Options does
// not set it, with the small thresholds of the test-only build.
const smallSegmentSize = 1 << 10

// sceneSegmentStarted is the scene of a new segment of a stream that starts
// because the next event does not fit in the last segment.
const sceneSegmentStarted = "stream_segment_started"

// Options are the options of a Store.
type Options struct {
	// SegmentSize is the size in bytes at which a segment ends and the next
	// segment starts. An event is never split, so a segment that holds one
	// event can be larger. 0 means DefaultSegmentSize.
	SegmentSize int64
}

// ErrClosed is the error of a Store after Close.
var ErrClosed = errors.New("the stream store is closed")

// headerSize is the size of the length and the checksum of a record.
const headerSize = 12

// readBufferSize is the size of the buffer that reads a segment.
const readBufferSize = 64 << 10

// segmentSuffix ends the name of each segment file.
const segmentSuffix = ".seg"

// crcTable is the table of CRC-32C.
var crcTable = crc32.MakeTable(crc32.Castagnoli)

// Store is the Stream layer in one directory. A Store is not safe for
// concurrent use.
//
// When a write or a sync fails, the Store breaks, because the files can then
// hold a part of the write. Every later method returns the error that broke
// it.
type Store struct {
	fs          vfs.FS
	dir         string
	segmentSize int64
	streams     map[uint64]*stream
	// rootDirty says that a stream directory was made or removed since the
	// last Sync.
	rootDirty bool
	closed    bool
	broken    error
}

// stream is one stream of a Store.
type stream struct {
	id  uint64
	dir string
	// segments holds the segments in the order of their positions.
	segments []*segment
	// dirExists says that the directory of the stream exists.
	dirExists bool
	// dirDirty says that a segment was made or removed since the last Sync.
	dirDirty bool
}

// segment is one segment file of a stream.
type segment struct {
	path  string
	first uint64
	count uint64
	// size is the size of the file: the records of its count events.
	size int64
	// file is open for writing, or nil. Only the last segment and the
	// segments that wait for Sync are open.
	file vfs.File
	// dirty says that the file changed since the last Sync.
	dirty bool
}

// length returns the number of events of the stream.
func (st *stream) length() uint64 {
	if len(st.segments) == 0 {
		return 0
	}
	last := st.segments[len(st.segments)-1]
	return last.first + last.count
}

// Open opens the Store in the directory dir on fsys, and makes the directory
// when it does not exist. It reads every segment, and fails when a segment
// does not hold whole events with good checksums, or when the segments of a
// stream do not follow one another.
func Open(fsys vfs.FS, dir string, opts Options) (*Store, error) {
	s := &Store{fs: fsys, dir: dir, segmentSize: opts.SegmentSize, streams: map[uint64]*stream{}}
	if s.segmentSize <= 0 {
		s.segmentSize = testport.Threshold(DefaultSegmentSize, smallSegmentSize)
	}
	if err := makeDir(fsys, dir); err != nil {
		return nil, fmt.Errorf("open the stream store in %s: %w", dir, err)
	}
	names, err := fsys.List(dir)
	if err != nil {
		return nil, fmt.Errorf("open the stream store in %s: %w", dir, diskerr.Corrupted(err))
	}
	for _, name := range names {
		id, ok := parseNumber(name)
		if !ok {
			return nil, fmt.Errorf("open the stream store in %s: %w", dir, diskerr.Corrupted(fmt.Errorf("the name %q is not the ID of a stream", name)))
		}
		st, err := s.load(id, filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("open the stream store in %s: %w", dir, err)
		}
		s.streams[id] = st
	}
	return s, nil
}

// load reads the segments of the stream id in the directory path.
func (s *Store) load(id uint64, path string) (*stream, error) {
	st := &stream{id: id, dir: path, dirExists: true}
	names, err := s.fs.List(path)
	if err != nil {
		return nil, diskerr.Corrupted(err)
	}
	for _, name := range names {
		first, ok := parseNumber(strings.TrimSuffix(name, segmentSuffix))
		if !ok || !strings.HasSuffix(name, segmentSuffix) {
			return nil, diskerr.Corrupted(fmt.Errorf("stream %d has the file %q, which is not a segment", id, name))
		}
		if want := st.length(); first != want {
			return nil, diskerr.Corrupted(fmt.Errorf("segment %s of stream %d starts at position %d, and the segments before it end at position %d", name, id, first, want))
		}
		seg := &segment{path: filepath.Join(path, name), first: first}
		info, err := s.fs.Stat(seg.path)
		if err != nil {
			return nil, diskerr.Corrupted(err)
		}
		seg.size = info.Size()
		if seg.count, err = s.read(seg, func([]byte) error { return nil }); err != nil {
			return nil, err
		}
		st.segments = append(st.segments, seg)
	}
	return st, nil
}

// Streams returns the IDs of the streams that have at least one event, in
// increasing order.
func (s *Store) Streams() []uint64 {
	var ids []uint64
	for id, st := range s.streams {
		if st.length() > 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// Len returns the number of events of the stream id. A stream that never
// got an event has 0.
func (s *Store) Len(id uint64) uint64 {
	if st, ok := s.streams[id]; ok {
		return st.length()
	}
	return 0
}

// check returns the error that every method returns now, or nil.
func (s *Store) check() error {
	if s.closed {
		return ErrClosed
	}
	return s.broken
}

// fail breaks the store with err, and returns err.
func (s *Store) fail(err error) error {
	s.broken = err
	return err
}

// Append adds events to the end of the stream id. position is the number of
// events that the stream has before the first of events: Append writes the
// events at that fixed position, and fails when the stream has another
// number of events.
func (s *Store) Append(id, position uint64, events [][]byte) error {
	if err := s.check(); err != nil {
		return err
	}
	st, ok := s.streams[id]
	if !ok {
		st = &stream{id: id, dir: filepath.Join(s.dir, formatNumber(id))}
		s.streams[id] = st
	}
	if n := st.length(); position != n {
		return fmt.Errorf("append %d events to stream %d at position %d: the stream has %d events", len(events), id, position, n)
	}
	for len(events) > 0 {
		seg, err := s.appendable(st, recordSize(events[0]))
		if err != nil {
			return s.fail(fmt.Errorf("append %d events to stream %d at position %d: %w", len(events), id, st.length(), diskerr.WriteFailed(err)))
		}
		n, size := 0, seg.size
		for n < len(events) && (n == 0 || size+recordSize(events[n]) <= s.segmentSize) {
			size += recordSize(events[n])
			n++
		}
		buf := make([]byte, 0, size-seg.size)
		for _, ev := range events[:n] {
			buf = appendRecord(buf, ev)
		}
		if _, err := seg.file.WriteAt(buf, seg.size); err != nil {
			return s.fail(fmt.Errorf("append %d events to stream %d at position %d: %w", len(events), id, st.length(), diskerr.WriteFailed(err)))
		}
		seg.size = size
		seg.count += uint64(n)
		seg.dirty = true
		events = events[n:]
	}
	return nil
}

// appendable returns the segment of st that gets the next record, of next
// bytes, and opens it for writing. It starts a new segment when st has none,
// or when the record does not fit in the last segment and that segment has
// an event.
func (s *Store) appendable(st *stream, next int64) (*segment, error) {
	if len(st.segments) > 0 {
		last := st.segments[len(st.segments)-1]
		if last.count == 0 || last.size+next <= s.segmentSize {
			if last.file == nil {
				f, err := s.fs.OpenReadWrite(last.path)
				if err != nil {
					return nil, err
				}
				last.file = f
			}
			return last, nil
		}
		testport.Scene(sceneSegmentStarted)
		// A segment that waits for Sync stays open, so that Sync can sync
		// it.
		if !last.dirty && last.file != nil {
			if err := last.file.Close(); err != nil {
				return nil, err
			}
			last.file = nil
		}
	}
	if !st.dirExists {
		if err := s.fs.Mkdir(st.dir); err != nil {
			return nil, err
		}
		st.dirExists = true
		s.rootDirty = true
	}
	first := st.length()
	seg := &segment{path: filepath.Join(st.dir, formatNumber(first)+segmentSuffix), first: first}
	f, err := s.fs.Create(seg.path)
	if err != nil {
		return nil, err
	}
	seg.file = f
	st.segments = append(st.segments, seg)
	st.dirDirty = true
	return seg, nil
}

// Scan calls fn with each event of the stream id, in the order of the
// positions. fn must not keep event after it returns. Scan stops at the first
// error of fn, and returns it. Scan fails when a segment does not hold what
// the Store wrote to it.
func (s *Store) Scan(id uint64, fn func(event []byte) error) error {
	if err := s.check(); err != nil {
		return err
	}
	st, ok := s.streams[id]
	if !ok {
		return nil
	}
	for _, seg := range st.segments {
		count, err := s.read(seg, fn)
		if err != nil {
			return err
		}
		if count != seg.count {
			return diskerr.Corrupted(fmt.Errorf("segment %s holds %d events, and the stream store wrote %d", seg.path, count, seg.count))
		}
	}
	return nil
}

// Segment is one segment file of a Store, and the size of the records in it.
type Segment struct {
	// Stream is the ID of the stream of the segment.
	Stream uint64
	// First is the position of the first event of the segment.
	First uint64
	// Size is the size in bytes of the records of the segment.
	Size int64
}

// Segments returns the segments of every stream, in the order of the streams
// and then of the positions. After Sync, each Size is durable.
func (s *Store) Segments() []Segment {
	var out []Segment
	for _, id := range slices.Sorted(maps.Keys(s.streams)) {
		for _, seg := range s.streams[id].segments {
			out = append(out, Segment{Stream: id, First: seg.first, Size: seg.size})
		}
	}
	return out
}

// ErrMissingData is in the chain of the error of Cut when a segment of the
// valid list is not on the disk, or is shorter than its size. The disk then
// lost data that a Sync made durable.
var ErrMissingData = errors.New("a segment does not hold the data that a sync made durable")

// Cut cuts the store in the directory dir on fsys back to valid, before Open.
// valid lists segments that Segments returned after a Sync. Cut truncates each
// segment of valid to its size, and removes every other segment, and every
// stream that has no segment in valid. A crash can leave written bytes after
// the size, and segments and streams that a later Sync did not make durable,
// so Open would refuse the store without the cut. Cut syncs what it changes.
//
// Cut fails, with ErrMissingData and diskerr.ErrDataCorrupted in the chain,
// when a segment of valid does not exist, or is shorter than its size. A
// failed read has diskerr.ErrDataCorrupted, and a failed write or sync has
// diskerr.ErrWriteFailed, as in the other methods. Cut leaves the names that
// are not streams and segments to Open, which refuses them.
func Cut(fsys vfs.FS, dir string, valid []Segment) error {
	if err := cut(fsys, dir, valid); err != nil {
		return fmt.Errorf("cut the stream store in %s back to %d segments: %w", dir, len(valid), err)
	}
	return nil
}

func cut(fsys vfs.FS, dir string, valid []Segment) error {
	// keep holds the size of each segment of valid, by stream and by first
	// position.
	keep := map[uint64]map[uint64]int64{}
	for _, seg := range valid {
		if keep[seg.Stream] == nil {
			keep[seg.Stream] = map[uint64]int64{}
		}
		keep[seg.Stream][seg.First] = seg.Size
	}
	var names []string
	switch info, err := fsys.Stat(dir); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return diskerr.Corrupted(err)
	case !info.IsDir():
		return &fs.PathError{Op: "cut", Path: dir, Err: syscall.ENOTDIR}
	default:
		if names, err = fsys.List(dir); err != nil {
			return diskerr.Corrupted(err)
		}
	}
	rootDirty := false
	for _, name := range names {
		id, ok := parseNumber(name)
		if !ok {
			continue
		}
		path := filepath.Join(dir, name)
		if keep[id] == nil {
			if err := vfs.RemoveAll(fsys, path); err != nil {
				return diskerr.WriteFailed(err)
			}
			rootDirty = true
			continue
		}
		if err := cutStream(fsys, id, path, keep[id]); err != nil {
			return err
		}
		delete(keep, id)
	}
	if len(keep) > 0 {
		id := slices.Min(slices.Collect(maps.Keys(keep)))
		first := slices.Min(slices.Collect(maps.Keys(keep[id])))
		return diskerr.Corrupted(fmt.Errorf("segment %s of stream %d: %w: the stream does not exist", formatNumber(first)+segmentSuffix, id, ErrMissingData))
	}
	if rootDirty {
		return diskerr.WriteFailed(syncDir(fsys, dir))
	}
	return nil
}

// cutStream cuts the segments of the stream id in the directory path back to
// the sizes of keep, by first position.
func cutStream(fsys vfs.FS, id uint64, path string, keep map[uint64]int64) error {
	names, err := fsys.List(path)
	if err != nil {
		return diskerr.Corrupted(err)
	}
	dirDirty := false
	for _, name := range names {
		digits, isSegment := strings.CutSuffix(name, segmentSuffix)
		first, ok := parseNumber(digits)
		if !isSegment || !ok {
			continue
		}
		file := filepath.Join(path, name)
		size, ok := keep[first]
		if !ok {
			if err := fsys.Remove(file); err != nil {
				return diskerr.WriteFailed(err)
			}
			dirDirty = true
			continue
		}
		delete(keep, first)
		if err := cutFile(fsys, file, size); err != nil {
			return fmt.Errorf("segment %s of stream %d: %w", name, id, err)
		}
	}
	if len(keep) > 0 {
		first := slices.Min(slices.Collect(maps.Keys(keep)))
		return diskerr.Corrupted(fmt.Errorf("segment %s of stream %d: %w: the segment does not exist", formatNumber(first)+segmentSuffix, id, ErrMissingData))
	}
	if dirDirty {
		return diskerr.WriteFailed(syncDir(fsys, path))
	}
	return nil
}

// cutFile truncates the file at path to size, and syncs it. It fails when
// the file is shorter than size.
func cutFile(fsys vfs.FS, path string, size int64) (err error) {
	info, err := fsys.Stat(path)
	if err != nil {
		return diskerr.Corrupted(err)
	}
	switch have := info.Size(); {
	case have < size:
		return diskerr.Corrupted(fmt.Errorf("%w: the segment has %d bytes, and %d bytes were durable", ErrMissingData, have, size))
	case have == size:
		return nil
	}
	f, err := fsys.OpenReadWrite(path)
	if err != nil {
		return diskerr.WriteFailed(err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			err = errors.Join(err, diskerr.WriteFailed(cerr))
		}
	}()
	if err := f.Truncate(size); err != nil {
		return diskerr.WriteFailed(err)
	}
	return diskerr.WriteFailed(f.Sync())
}

// Truncate keeps the first n events of the stream id, and removes the
// events after them. It fails when the stream has fewer than n events.
func (s *Store) Truncate(id, n uint64) error {
	if err := s.check(); err != nil {
		return err
	}
	have := s.Len(id)
	if n > have {
		return fmt.Errorf("truncate stream %d to %d events: the stream has %d events", id, n, have)
	}
	if n == have {
		return nil
	}
	if err := s.truncate(s.streams[id], n); err != nil {
		return s.fail(fmt.Errorf("truncate stream %d to %d events: %w", id, n, err))
	}
	return nil
}

// truncate keeps the first n events of st. st has more than n events.
func (s *Store) truncate(st *stream, n uint64) error {
	for len(st.segments) > 0 {
		last := st.segments[len(st.segments)-1]
		if last.first < n {
			break
		}
		if last.file != nil {
			if err := last.file.Close(); err != nil {
				return diskerr.WriteFailed(err)
			}
			last.file = nil
		}
		if err := s.fs.Remove(last.path); err != nil {
			return diskerr.WriteFailed(err)
		}
		st.segments = st.segments[:len(st.segments)-1]
		st.dirDirty = true
	}
	if len(st.segments) == 0 {
		if err := s.fs.Remove(st.dir); err != nil {
			return diskerr.WriteFailed(err)
		}
		delete(s.streams, st.id)
		s.rootDirty = true
		return nil
	}
	last := st.segments[len(st.segments)-1]
	if last.first+last.count == n {
		return nil
	}
	// keep is the number of bytes of the records of the events that last
	// keeps.
	var keep int64
	var kept uint64
	if _, err := s.read(last, func(ev []byte) error {
		if kept < n-last.first {
			keep += recordSize(ev)
			kept++
		}
		return nil
	}); err != nil {
		return err
	}
	if last.file == nil {
		f, err := s.fs.OpenReadWrite(last.path)
		if err != nil {
			return diskerr.WriteFailed(err)
		}
		last.file = f
	}
	if err := last.file.Truncate(keep); err != nil {
		return diskerr.WriteFailed(err)
	}
	last.size = keep
	last.count = n - last.first
	last.dirty = true
	return nil
}

// Sync makes every write before it durable: the events, the new segments and
// streams, and the removed ones.
func (s *Store) Sync() error {
	if err := s.check(); err != nil {
		return err
	}
	if err := s.sync(); err != nil {
		return s.fail(fmt.Errorf("sync the stream store in %s: %w", s.dir, diskerr.WriteFailed(err)))
	}
	return nil
}

// sync syncs the files, then the directories of the streams, and then the
// directory of the store, so that each name is durable only after what it
// names.
func (s *Store) sync() error {
	ids := slices.Sorted(maps.Keys(s.streams))
	for _, id := range ids {
		st := s.streams[id]
		for i, seg := range st.segments {
			if seg.dirty {
				if err := seg.file.Sync(); err != nil {
					return err
				}
				seg.dirty = false
			}
			if i < len(st.segments)-1 && seg.file != nil {
				if err := seg.file.Close(); err != nil {
					return err
				}
				seg.file = nil
			}
		}
	}
	for _, id := range ids {
		st := s.streams[id]
		if st.dirDirty {
			if err := syncDir(s.fs, st.dir); err != nil {
				return err
			}
			st.dirDirty = false
		}
	}
	if s.rootDirty {
		if err := syncDir(s.fs, s.dir); err != nil {
			return err
		}
		s.rootDirty = false
	}
	return nil
}

// Close syncs the Store, and closes its files. After Close, every method
// that returns an error returns ErrClosed. When the Store is broken, Close
// closes the files, and returns the error that broke it.
func (s *Store) Close() error {
	if s.closed {
		return ErrClosed
	}
	err := s.broken
	if err == nil {
		err = s.Sync()
	}
	s.closed = true
	for _, st := range s.streams {
		for _, seg := range st.segments {
			if seg.file != nil {
				if cerr := seg.file.Close(); cerr != nil {
					err = errors.Join(err, fmt.Errorf("close segment %s: %w", seg.path, diskerr.WriteFailed(cerr)))
				}
				seg.file = nil
			}
		}
	}
	return err
}

// read calls fn with each event of seg, and returns the number of events. It
// fails when the size of seg is not whole records, when a checksum does not
// match, or when a read fails. These errors have the mark of corrupted data.
// The errors of fn have no mark.
func (s *Store) read(seg *segment, fn func(event []byte) error) (count uint64, err error) {
	f, err := s.fs.Open(seg.path)
	if err != nil {
		return 0, diskerr.Corrupted(err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			err = errors.Join(err, diskerr.Corrupted(cerr))
		}
	}()
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, seg.size), readBufferSize)
	var header [headerSize]byte
	for off := int64(0); off < seg.size; {
		rest := seg.size - off
		if rest < headerSize {
			return count, diskerr.Corrupted(fmt.Errorf("segment %s has %d bytes after its last whole event, at offset %d", seg.path, rest, off))
		}
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return count, diskerr.Corrupted(fmt.Errorf("read segment %s at offset %d: %w", seg.path, off, err))
		}
		length := binary.BigEndian.Uint64(header[:8])
		if length > uint64(rest-headerSize) {
			return count, diskerr.Corrupted(fmt.Errorf("segment %s has %d bytes after its last whole event, at offset %d", seg.path, rest, off))
		}
		event := make([]byte, length)
		if _, err := io.ReadFull(r, event); err != nil {
			return count, diskerr.Corrupted(fmt.Errorf("read segment %s at offset %d: %w", seg.path, off, err))
		}
		if got, want := checksum(header[:8], event), binary.BigEndian.Uint32(header[8:]); got != want {
			return count, diskerr.Corrupted(fmt.Errorf("the event at offset %d of segment %s has the checksum %08x, and its bytes have the checksum %08x", off, seg.path, want, got))
		}
		if err := fn(event); err != nil {
			return count, err
		}
		count++
		off += headerSize + int64(length)
	}
	return count, nil
}

// recordSize returns the size of the record of ev.
func recordSize(ev []byte) int64 { return headerSize + int64(len(ev)) }

// appendRecord appends the record of ev to buf.
func appendRecord(buf, ev []byte) []byte {
	start := len(buf)
	buf = binary.BigEndian.AppendUint64(buf, uint64(len(ev)))
	sum := checksum(buf[start:], ev)
	buf = binary.BigEndian.AppendUint32(buf, sum)
	return append(buf, ev...)
}

// checksum returns the CRC-32C of length and then event.
func checksum(length, event []byte) uint32 {
	return crc32.Update(crc32.Checksum(length, crcTable), crcTable, event)
}

// formatNumber returns the name of n: 20 decimal digits.
func formatNumber(n uint64) string { return fmt.Sprintf("%020d", n) }

// parseNumber returns the number that the name of 20 decimal digits names.
func parseNumber(name string) (uint64, bool) {
	if len(name) != 20 {
		return 0, false
	}
	n, err := strconv.ParseUint(name, 10, 64)
	return n, err == nil && formatNumber(n) == name
}

// makeDir makes the directory dir and each parent that does not exist, and
// syncs the parent of each directory that it makes.
func makeDir(fsys vfs.FS, dir string) error {
	info, err := fsys.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrExist}
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return diskerr.Corrupted(err)
	}
	parent := filepath.Dir(dir)
	if parent != dir {
		if err := makeDir(fsys, parent); err != nil {
			return err
		}
	}
	if err := fsys.Mkdir(dir); err != nil {
		return diskerr.WriteFailed(err)
	}
	return diskerr.WriteFailed(syncDir(fsys, parent))
}

// syncDir makes the names in the directory dir durable.
func syncDir(fsys vfs.FS, dir string) (err error) {
	d, err := fsys.OpenDir(dir)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := d.Close(); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}()
	return d.Sync()
}
