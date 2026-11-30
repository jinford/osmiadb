package stream_test

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jinford/osmiadb/internal/diskerr"
	"github.com/jinford/osmiadb/internal/storage/stream"
	"github.com/jinford/osmiadb/internal/vfs"
)

// small makes a segment hold two events of two bytes: a record of such an
// event has 14 bytes.
var small = stream.Options{SegmentSize: 40}

// open opens a Store in the directory "streams" on fsys. It closes the Store
// at the end of the test, unless the test closed it.
func open(t *testing.T, fsys vfs.FS, opts stream.Options) *stream.Store {
	t.Helper()
	s, err := stream.Open(fsys, "streams", opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil && !errors.Is(err, stream.ErrClosed) {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// closeStore closes s, and fails the test on an error.
func closeStore(t *testing.T, s *stream.Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func events(evs ...string) [][]byte {
	var out [][]byte
	for _, ev := range evs {
		out = append(out, []byte(ev))
	}
	return out
}

// mustAppend appends the events to the stream id at position.
func mustAppend(t *testing.T, s *stream.Store, id, position uint64, evs ...string) {
	t.Helper()
	if err := s.Append(id, position, events(evs...)); err != nil {
		t.Fatalf("Append(%d, %d, %q): %v", id, position, evs, err)
	}
}

// read returns the events of the stream id.
func read(t *testing.T, s *stream.Store, id uint64) []string {
	t.Helper()
	var got []string
	if err := s.Scan(id, func(ev []byte) error {
		got = append(got, string(ev))
		return nil
	}); err != nil {
		t.Fatalf("Scan(%d): %v", id, err)
	}
	return got
}

// checkStream fails the test when the stream id does not have the events
// want.
func checkStream(t *testing.T, s *stream.Store, id uint64, want ...string) {
	t.Helper()
	if got := read(t, s, id); !slices.Equal(got, want) {
		t.Errorf("stream %d has the events %q, want %q", id, got, want)
	}
	if got := s.Len(id); got != uint64(len(want)) {
		t.Errorf("Len(%d) = %d, want %d", id, got, len(want))
	}
}

// segments returns the names of the segment files of the stream id.
func segments(t *testing.T, fsys vfs.FS, id uint64) []string {
	t.Helper()
	names, err := fsys.List(streamDir(id))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return names
}

func streamDir(id uint64) string { return filepath.Join("streams", fmt.Sprintf("%020d", id)) }

func segmentName(first uint64) string { return fmt.Sprintf("%020d.seg", first) }

func TestAppendKeepsTheEventsOfEachStreamInOrder(t *testing.T) {
	fsys := vfs.NewMem()
	s := open(t, fsys, small)
	mustAppend(t, s, 1, 0, "e0")
	mustAppend(t, s, 2, 0, "f0", "f1", "f2")
	mustAppend(t, s, 1, 1, "e1", "e2", "e3")
	mustAppend(t, s, 1, 4, strings.Repeat("x", 100))
	mustAppend(t, s, 1, 5, "e5", "")
	mustAppend(t, s, 1, 7)
	want1 := []string{"e0", "e1", "e2", "e3", strings.Repeat("x", 100), "e5", ""}
	check := func(t *testing.T, s *stream.Store) {
		t.Helper()
		if got := s.Streams(); !slices.Equal(got, []uint64{1, 2}) {
			t.Errorf("Streams = %v, want [1 2]", got)
		}
		checkStream(t, s, 1, want1...)
		checkStream(t, s, 2, "f0", "f1", "f2")
		checkStream(t, s, 3)
	}
	check(t, s)
	// A segment ends at 40 bytes. The event of 100 bytes has a segment of
	// its own.
	if got, want := segments(t, fsys, 1), []string{segmentName(0), segmentName(2), segmentName(4), segmentName(5)}; !slices.Equal(got, want) {
		t.Errorf("stream 1 has the segments %q, want %q", got, want)
	}
	closeStore(t, s)
	check(t, open(t, fsys, small))
}

func TestAppendRefusesAnotherPosition(t *testing.T) {
	s := open(t, vfs.NewMem(), small)
	if err := s.Append(1, 1, events("e1")); err == nil {
		t.Error("Append at position 1 of an empty stream succeeded, want an error")
	}
	mustAppend(t, s, 1, 0, "e0", "e1")
	for _, position := range []uint64{0, 1, 3} {
		if err := s.Append(1, position, events("x")); err == nil {
			t.Errorf("Append at position %d of a stream with 2 events succeeded, want an error", position)
		}
	}
	// The refused appends did not change the stream or break the store.
	mustAppend(t, s, 1, 2, "e2")
	checkStream(t, s, 1, "e0", "e1", "e2")
}

func TestTruncateKeepsTheFirstEvents(t *testing.T) {
	all := []string{"e0", "e1", "e2", "e3", "e4", "e5"}
	cases := []struct {
		name     string
		keep     uint64
		segments []string
	}{
		{"in a segment", 3, []string{segmentName(0), segmentName(2)}},
		{"at the start of a segment", 4, []string{segmentName(0), segmentName(2)}},
		{"every event", 6, []string{segmentName(0), segmentName(2), segmentName(4)}},
		{"no event", 0, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := vfs.NewMem()
			s := open(t, fsys, small)
			mustAppend(t, s, 1, 0, all...)
			mustAppend(t, s, 2, 0, "f0")
			if err := s.Truncate(1, c.keep); err != nil {
				t.Fatalf("Truncate: %v", err)
			}
			check := func(t *testing.T, s *stream.Store) {
				t.Helper()
				checkStream(t, s, 1, all[:c.keep]...)
				checkStream(t, s, 2, "f0")
				wantStreams := []uint64{1, 2}
				if c.keep == 0 {
					wantStreams = []uint64{2}
				}
				if got := s.Streams(); !slices.Equal(got, wantStreams) {
					t.Errorf("Streams = %v, want %v", got, wantStreams)
				}
			}
			check(t, s)
			if c.keep == 0 {
				if _, err := fsys.Stat(streamDir(1)); err == nil {
					t.Errorf("the directory of stream 1 exists after it lost every event")
				}
			} else if got := segments(t, fsys, 1); !slices.Equal(got, c.segments) {
				t.Errorf("stream 1 has the segments %q, want %q", got, c.segments)
			}
			closeStore(t, s)
			s = open(t, fsys, small)
			check(t, s)
			// The stream gets new events at its new end.
			mustAppend(t, s, 1, c.keep, "new")
			checkStream(t, s, 1, append(slices.Clone(all[:c.keep]), "new")...)
		})
	}
}

func TestTruncateRefusesMoreEventsThanTheStreamHas(t *testing.T) {
	s := open(t, vfs.NewMem(), small)
	mustAppend(t, s, 1, 0, "e0")
	if err := s.Truncate(1, 2); err == nil {
		t.Error("Truncate to 2 events of a stream with 1 event succeeded, want an error")
	}
	if err := s.Truncate(9, 1); err == nil {
		t.Error("Truncate to 1 event of a stream with no event succeeded, want an error")
	}
	checkStream(t, s, 1, "e0")
}

func TestScanStopsAtTheErrorOfItsFunction(t *testing.T) {
	s := open(t, vfs.NewMem(), small)
	mustAppend(t, s, 1, 0, "e0", "e1", "e2")
	stop := errors.New("stop")
	calls := 0
	err := s.Scan(1, func([]byte) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Errorf("Scan returned %v after %d calls, want %v after 1 call", err, calls, stop)
	}
}

// TestOpenRefusesFilesThatTheStoreDidNotWrite changes the files of a closed
// Store. Open fails on each change, because the files no longer hold whole
// events of streams whose segments follow one another.
func TestOpenRefusesFilesThatTheStoreDidNotWrite(t *testing.T) {
	seg := func(first uint64) string { return filepath.Join(streamDir(1), segmentName(first)) }
	cases := []struct {
		name   string
		change func(t *testing.T, fsys *vfs.Mem)
	}{
		{"a segment that ends in a part of an event", func(t *testing.T, fsys *vfs.Mem) {
			truncate(t, fsys, seg(2), 27)
		}},
		{"a segment that ends in a part of the length of an event", func(t *testing.T, fsys *vfs.Mem) {
			truncate(t, fsys, seg(2), 20)
		}},
		{"a changed byte of an event", func(t *testing.T, fsys *vfs.Mem) {
			writeAt(t, fsys, seg(2), []byte("X"), 12)
		}},
		{"a changed byte of a length", func(t *testing.T, fsys *vfs.Mem) {
			writeAt(t, fsys, seg(2), []byte{0}, 7)
		}},
		{"a missing segment in the middle", func(t *testing.T, fsys *vfs.Mem) {
			remove(t, fsys, seg(2))
		}},
		{"a missing first segment", func(t *testing.T, fsys *vfs.Mem) {
			remove(t, fsys, seg(0))
		}},
		{"a file that is not a segment", func(t *testing.T, fsys *vfs.Mem) {
			create(t, fsys, filepath.Join(streamDir(1), "notes.txt"))
		}},
		{"a name that is not a stream", func(t *testing.T, fsys *vfs.Mem) {
			create(t, fsys, filepath.Join("streams", "1"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := vfs.NewMem()
			s := open(t, fsys, small)
			mustAppend(t, s, 1, 0, "e0", "e1", "e2", "e3", "e4")
			closeStore(t, s)
			c.change(t, fsys)
			s, err := stream.Open(fsys, "streams", small)
			if err == nil {
				closeStore(t, s)
				t.Fatal("Open succeeded, want an error")
			}
			if !errors.Is(err, diskerr.ErrDataCorrupted) || errors.Is(err, diskerr.ErrWriteFailed) {
				t.Errorf("Open returned %v, want an error with the mark of corrupted data", err)
			}
		})
	}
}

// TestScanReportsCorruptedData changes a byte of an event after the Store
// wrote it. Scan fails with the mark of corrupted data, and does not skip the
// event.
func TestScanReportsCorruptedData(t *testing.T) {
	fsys := vfs.NewMem()
	s := open(t, fsys, small)
	mustAppend(t, s, 1, 0, "e0", "e1")
	writeAt(t, fsys, filepath.Join(streamDir(1), segmentName(0)), []byte("X"), 12)
	var got []string
	err := s.Scan(1, func(ev []byte) error {
		got = append(got, string(ev))
		return nil
	})
	if !errors.Is(err, diskerr.ErrDataCorrupted) || errors.Is(err, diskerr.ErrWriteFailed) {
		t.Errorf("Scan returned %v, want an error with the mark of corrupted data", err)
	}
	if len(got) != 0 {
		t.Errorf("Scan gave the events %q before the changed one, want none", got)
	}
}

func truncate(t *testing.T, fsys vfs.FS, name string, size int64) {
	t.Helper()
	f, err := fsys.OpenReadWrite(name)
	if err != nil {
		t.Fatalf("OpenReadWrite: %v", err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func writeAt(t *testing.T, fsys vfs.FS, name string, data []byte, off int64) {
	t.Helper()
	f, err := fsys.OpenReadWrite(name)
	if err != nil {
		t.Fatalf("OpenReadWrite: %v", err)
	}
	if _, err := f.WriteAt(data, off); err != nil {
		t.Fatalf("WriteAt: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func remove(t *testing.T, fsys vfs.FS, name string) {
	t.Helper()
	if err := fsys.Remove(name); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

func create(t *testing.T, fsys vfs.FS, name string) {
	t.Helper()
	f, err := fsys.Create(name)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestStoreFailsAfterClose(t *testing.T) {
	s, err := stream.Open(vfs.NewMem(), "streams", small)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	mustAppend(t, s, 1, 0, "e0")
	closeStore(t, s)
	calls := map[string]error{
		"Append":   s.Append(1, 1, events("e1")),
		"Scan":     s.Scan(1, func([]byte) error { return nil }),
		"Truncate": s.Truncate(1, 0),
		"Sync":     s.Sync(),
		"Close":    s.Close(),
	}
	for name, err := range calls {
		if !errors.Is(err, stream.ErrClosed) {
			t.Errorf("%s after Close returned %v, want %v", name, err, stream.ErrClosed)
		}
	}
}

func TestSegmentsListsEverySegmentWithTheSizeOfItsRecords(t *testing.T) {
	s := open(t, vfs.NewMem(), small)
	mustAppend(t, s, 2, 0, "f0")
	mustAppend(t, s, 1, 0, "e0", "e1", "e2", "e3", "e4")
	want := []stream.Segment{
		{Stream: 1, First: 0, Size: 28},
		{Stream: 1, First: 2, Size: 28},
		{Stream: 1, First: 4, Size: 14},
		{Stream: 2, First: 0, Size: 14},
	}
	if got := s.Segments(); !slices.Equal(got, want) {
		t.Errorf("Segments = %v, want %v", got, want)
	}
}

// TestCutGoesBackToTheValidSegments writes after the segments that Cut
// keeps: more events, a part of a record, new segments, and a new stream.
// Cut goes back to the valid segments, and the store opens with the events
// that they hold.
func TestCutGoesBackToTheValidSegments(t *testing.T) {
	fsys := vfs.NewMem()
	s := open(t, fsys, small)
	mustAppend(t, s, 1, 0, "e0", "e1", "e2")
	mustAppend(t, s, 2, 0, "f0")
	if err := s.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	valid := s.Segments()
	mustAppend(t, s, 1, 3, "e3", "e4", "e5")
	mustAppend(t, s, 2, 1, "f1")
	mustAppend(t, s, 3, 0, "g0")
	closeStore(t, s)
	// A part of a record after the last whole event of a valid segment.
	writeAt(t, fsys, filepath.Join(streamDir(2), segmentName(0)), []byte{0, 0, 0}, 28)

	if err := stream.Cut(fsys, "streams", valid); err != nil {
		t.Fatalf("Cut: %v", err)
	}
	again := open(t, fsys, small)
	checkStream(t, again, 1, "e0", "e1", "e2")
	checkStream(t, again, 2, "f0")
	checkStream(t, again, 3)
	if got := again.Segments(); !slices.Equal(got, valid) {
		t.Errorf("after Cut, Segments = %v, want %v", got, valid)
	}
	if got, want := segments(t, fsys, 1), []string{segmentName(0), segmentName(2)}; !slices.Equal(got, want) {
		t.Errorf("after Cut, stream 1 has the files %q, want %q", got, want)
	}
	if _, err := fsys.Stat(streamDir(3)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after Cut, the directory of stream 3 has Stat error %v, want %v", err, fs.ErrNotExist)
	}
	mustAppend(t, again, 1, 3, "e3")
	checkStream(t, again, 1, "e0", "e1", "e2", "e3")
}

func TestCutOfNoSegmentsRemovesEveryStream(t *testing.T) {
	t.Run("a store", func(t *testing.T) {
		fsys := vfs.NewMem()
		s := open(t, fsys, small)
		mustAppend(t, s, 1, 0, "e0", "e1", "e2")
		closeStore(t, s)
		if err := stream.Cut(fsys, "streams", nil); err != nil {
			t.Fatalf("Cut: %v", err)
		}
		if got := open(t, fsys, small).Streams(); len(got) != 0 {
			t.Errorf("after Cut, the store has the streams %v, want none", got)
		}
	})
	t.Run("no directory", func(t *testing.T) {
		if err := stream.Cut(vfs.NewMem(), "streams", nil); err != nil {
			t.Fatalf("Cut: %v", err)
		}
	})
}

// TestCutRefusesSegmentsThatLostData cuts back to segments that the disk
// does not hold whole. The disk lost data that a sync made durable, so Cut
// fails with ErrMissingData, and reports corrupted data.
func TestCutRefusesSegmentsThatLostData(t *testing.T) {
	seg := filepath.Join(streamDir(1), segmentName(2))
	cases := []struct {
		name   string
		change func(t *testing.T, fsys *vfs.Mem)
	}{
		{"a shorter segment", func(t *testing.T, fsys *vfs.Mem) { truncate(t, fsys, seg, 13) }},
		{"a missing segment", func(t *testing.T, fsys *vfs.Mem) { remove(t, fsys, seg) }},
		{"a missing stream", func(t *testing.T, fsys *vfs.Mem) {
			if err := vfs.RemoveAll(fsys, streamDir(1)); err != nil {
				t.Fatalf("RemoveAll: %v", err)
			}
		}},
		{"no directory", func(t *testing.T, fsys *vfs.Mem) {
			if err := vfs.RemoveAll(fsys, "streams"); err != nil {
				t.Fatalf("RemoveAll: %v", err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := vfs.NewMem()
			s := open(t, fsys, small)
			mustAppend(t, s, 1, 0, "e0", "e1", "e2")
			valid := s.Segments()
			closeStore(t, s)
			c.change(t, fsys)
			if err := stream.Cut(fsys, "streams", valid); !errors.Is(err, stream.ErrMissingData) || !errors.Is(err, diskerr.ErrDataCorrupted) {
				t.Fatalf("Cut returned %v, want an error with %v and %v", err, stream.ErrMissingData, diskerr.ErrDataCorrupted)
			}
		})
	}
}
