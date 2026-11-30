package wal

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/vfs"
)

// TestGroupCommitWritesAndSyncsOncePerGroup checks that the Log commits the
// entries that arrive while it writes as one group, with one write and one
// sync, and that an entry is committed only after the sync of its group.
func TestGroupCommitWritesAndSyncsOncePerGroup(t *testing.T) {
	cases := []struct {
		name string
		opts Options
		// want is the number of entries of each frame.
		want []int
	}{
		{"one group for the entries that wait", Options{}, []int{1, 9}},
		{"a group stops at its size", Options{maxGroup: 3 * (entryHeaderSize + len("entry 10"))}, []int{1, 3, 3, 3}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The test runs in a bubble. synctest.Wait returns when every
			// other goroutine of the bubble waits. So the test knows, with
			// no wait on time, that the Log is in its first sync, and that
			// nothing is committed while that sync waits.
			synctest.Test(t, func(t *testing.T) {
				var mu sync.Mutex
				counts := map[string]int{}
				armed, blocked := false, false
				release := make(chan struct{})
				// When the test fails, the sync must not wait on.
				endSync := sync.OnceFunc(func() { close(release) })
				defer endSync()
				fsys := &hookFS{FS: vfs.NewMem(), hook: func(op, _ string) error {
					mu.Lock()
					if !armed {
						mu.Unlock()
						return nil
					}
					counts[op]++
					block := op == opSync && !blocked
					blocked = blocked || block
					mu.Unlock()
					if block {
						// The first sync waits, and the entries after the
						// first arrive meanwhile.
						<-release
					}
					return nil
				}}
				l := mustOpen(t, fsys, c.opts)
				mu.Lock()
				armed = true
				mu.Unlock()

				mustAppend(t, l, payload(1))
				synctest.Wait()
				mu.Lock()
				inSync := blocked
				mu.Unlock()
				if !inSync {
					t.Fatal("the Log did not sync the first entry")
				}
				for i := 2; i <= 10; i++ {
					mustAppend(t, l, payload(i))
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				waited := make(chan error, 1)
				go func() { waited <- l.WaitCommitted(ctx, 1) }()
				synctest.Wait()
				select {
				case err := <-waited:
					t.Fatalf("WaitCommitted(1) while the sync waits = %v, want a call that waits", err)
				default:
				}
				if got := l.CommittedLSN(); got != 0 {
					t.Errorf("CommittedLSN while the sync waits = %d, want 0", got)
				}
				// The call still waits for the commit, so it ends with its
				// context.
				cancel()
				if err := <-waited; !errors.Is(err, context.Canceled) {
					t.Errorf("WaitCommitted(1) after the end of its context = %v, want %v", err, context.Canceled)
				}
				endSync()
				if err := l.WaitCommitted(t.Context(), 10); err != nil {
					t.Fatalf("WaitCommitted(10): %v", err)
				}
				mu.Lock()
				armed = false
				writes, syncs := counts[opWrite], counts[opSync]
				mu.Unlock()
				if writes != len(c.want) || syncs != len(c.want) {
					t.Errorf("the Log wrote %d times and synced %d times, want %d of each, one for each group", writes, syncs, len(c.want))
				}
				if got := frameCounts(t, fsys, segmentPath(1)); !slices.Equal(got, c.want) {
					t.Errorf("the frames hold %v entries, want %v", got, c.want)
				}
				checkCollected(t, collect(t, l), 0, nil, payloads(1, 10))
			})
		})
	}
}

// TestCloseWritesTheEntriesItTook checks that Close commits the entries that
// Append took before it.
func TestCloseWritesTheEntriesItTook(t *testing.T) {
	fsys := vfs.NewMem()
	l := mustOpen(t, fsys, Options{})
	for i := 1; i <= 5; i++ {
		mustAppend(t, l, payload(i))
	}
	mustClose(t, l)
	l = mustOpen(t, fsys, Options{})
	if got := l.CommittedLSN(); got != 5 {
		t.Fatalf("CommittedLSN after the restart = %d, want 5", got)
	}
	checkCollected(t, collect(t, l), 0, nil, payloads(1, 5))
}

// TestAppendRefusesATooLargeEntry checks the limit on the size of an entry.
func TestAppendRefusesATooLargeEntry(t *testing.T) {
	l := mustOpen(t, vfs.NewMem(), Options{maxEntry: 8})
	if lsn, err := l.Append(t.Context(), []byte("123456789")); err == nil {
		t.Fatalf("Append of 9 bytes with a limit of 8 returned LSN %d, want an error", lsn)
	} else if !strings.Contains(err.Error(), "9 bytes") || !strings.Contains(err.Error(), "at most 8 bytes") {
		t.Errorf("the error %q does not give the size and the limit", err)
	}
	if got := mustAppend(t, l, []byte("12345678")); got != 1 {
		t.Errorf("Append after the refused entry returned LSN %d, want 1", got)
	}
}

// TestSaveSnapshotRemovesSegments checks that SaveSnapshot removes the
// segments whose entries are all in the snapshot, keeps the last segment, and
// that a restart starts from the snapshot.
func TestSaveSnapshotRemovesSegments(t *testing.T) {
	fsys := vfs.NewMem()
	// Each segment holds one frame.
	opts := Options{SegmentSize: 1}
	l := mustOpen(t, fsys, opts)
	appendCommitted(t, l, payloads(1, 6)...)
	if got := len(segments(t, fsys)); got != 6 {
		t.Fatalf("the WAL has %d segments, want 6", got)
	}
	if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 4, Data: []byte("state 4")}); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if got, want := segments(t, fsys), []string{segmentName(5), segmentName(6)}; !slices.Equal(got, want) {
		t.Errorf("the segments after the snapshot at LSN 4 are %v, want %v", got, want)
	}
	checkCollected(t, collect(t, l), 4, []byte("state 4"), payloads(5, 6))

	// A snapshot at the last entry keeps the last segment.
	if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 6, Data: []byte("state 6")}); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if got, want := segments(t, fsys), []string{segmentName(6)}; !slices.Equal(got, want) {
		t.Errorf("the segments after the snapshot at LSN 6 are %v, want %v", got, want)
	}
	mustClose(t, l)

	l = mustOpen(t, fsys, opts)
	checkCollected(t, collect(t, l), 6, []byte("state 6"), nil)
	appendCommitted(t, l, payload(7))
	mustClose(t, l)
	l = mustOpen(t, fsys, opts)
	checkCollected(t, collect(t, l), 6, []byte("state 6"), payloads(7, 7))
}

// TestOpenFinishesWhatACrashStopped checks that Open removes the files that
// the Log did not rename, and the segments that a snapshot replaced, and
// keeps the files that are not its own.
func TestOpenFinishesWhatACrashStopped(t *testing.T) {
	f := &faults{}
	fsys := &hookFS{FS: vfs.NewMem(), hook: f.hook}
	opts := Options{SegmentSize: 1}
	l := mustOpen(t, fsys, opts)
	appendCommitted(t, l, payloads(1, 4)...)
	f.arm(opRemove, isSegment)
	if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 3}); !errors.Is(err, loglayer.ErrWriteFailed) {
		t.Fatalf("SaveSnapshot with a failed removal = %v, want an error of a failed write", err)
	}
	f.disarm()
	mustClose(t, l)
	for _, name := range []string{"snapshot.tmp", segmentName(9) + ".tmp", "notes"} {
		if err := writeFile(fsys, dir+"/"+name, []byte("left")); err != nil {
			t.Fatal(err)
		}
	}

	l = mustOpen(t, fsys, opts)
	names, err := fsys.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{segmentName(4), lockName, "notes", snapshotName}; !slices.Equal(names, want) {
		t.Errorf("the WAL directory holds %v after Open, want %v", names, want)
	}
	checkCollected(t, collect(t, l), 3, nil, payloads(4, 4))
}

// TestOpenCutsATornTail checks that Open takes a last frame that a crash
// wrote in part for a torn tail, not for corrupted data. It cuts the frame,
// and the next entry takes its place.
func TestOpenCutsATornTail(t *testing.T) {
	// build writes three entries, and then last, each in a frame of its own.
	// It returns the disk and the offsets of the start and the end of the
	// frame of last.
	build := func(t *testing.T, last []byte) (*vfs.Mem, int64, int64) {
		t.Helper()
		fsys := vfs.NewMem()
		l := mustOpen(t, fsys, Options{})
		appendCommitted(t, l, payloads(1, 3)...)
		start := fileSize(t, fsys, segmentPath(1))
		appendCommitted(t, l, last)
		end := fileSize(t, fsys, segmentPath(1))
		mustClose(t, l)
		return fsys, start, end
	}
	// check opens the WAL, and checks that it has the entries up to the LSN
	// kept, and that an entry after them survives a restart.
	check := func(t *testing.T, fsys vfs.FS, kept int) {
		t.Helper()
		l := mustOpen(t, fsys, Options{})
		if got := l.CommittedLSN(); got != statemachine.LSN(kept) {
			t.Fatalf("CommittedLSN after Open = %d, want %d", got, kept)
		}
		checkCollected(t, collect(t, l), 0, nil, payloads(1, kept))
		appendCommitted(t, l, []byte("after the cut"))
		mustClose(t, l)
		l = mustOpen(t, fsys, Options{})
		checkCollected(t, collect(t, l), 0, nil, append(payloads(1, kept), []byte("after the cut")))
		mustClose(t, l)
	}
	large := bytes.Repeat([]byte("x"), 3*sectorSize)

	t.Run("the file ends in the frame", func(t *testing.T) {
		_, start, end := build(t, payload(4))
		for cut := start; cut < end; cut++ {
			fsys, _, _ := build(t, payload(4))
			truncate(t, fsys, segmentPath(1), cut)
			check(t, fsys, 3)
		}
	})
	t.Run("the frame reads as zeros", func(t *testing.T) {
		fsys, start, end := build(t, payload(4))
		writeAt(t, fsys, segmentPath(1), make([]byte, end-start), start)
		check(t, fsys, 3)
	})
	t.Run("the first bytes of the header are written, and the rest reads as zeros", func(t *testing.T) {
		fsys, start, end := build(t, payload(4))
		writeAt(t, fsys, segmentPath(1), make([]byte, end-start-10), start+10)
		check(t, fsys, 3)
	})
	t.Run("the end of the frame from a sector reads as zeros", func(t *testing.T) {
		fsys, start, end := build(t, large)
		from := (start/sectorSize + 2) * sectorSize
		writeAt(t, fsys, segmentPath(1), make([]byte, end-from), from)
		check(t, fsys, 3)
	})
	t.Run("a sector in the frame reads as zeros", func(t *testing.T) {
		fsys, start, _ := build(t, large)
		writeAt(t, fsys, segmentPath(1), make([]byte, sectorSize), (start/sectorSize+1)*sectorSize)
		check(t, fsys, 3)
	})
	t.Run("zeros follow the last frame", func(t *testing.T) {
		fsys, _, end := build(t, payload(4))
		writeAt(t, fsys, segmentPath(1), make([]byte, 100), end)
		check(t, fsys, 4)
	})
}

// TestOpenReportsCorruptedData checks that Open reports committed data that
// fails a check as corrupted, and does not skip it.
func TestOpenReportsCorruptedData(t *testing.T) {
	// build writes the entries 1 to 3 and last in one segment, each in a
	// frame of its own. It returns the disk and the offsets of the frames:
	// frame i is from offs[i-1] to offs[i].
	build := func(t *testing.T, last []byte) (*vfs.Mem, []int64) {
		t.Helper()
		fsys := vfs.NewMem()
		l := mustOpen(t, fsys, Options{})
		offs := []int64{fileSize(t, fsys, segmentPath(1))}
		for _, data := range append(payloads(1, 3), last) {
			appendCommitted(t, l, data)
			offs = append(offs, fileSize(t, fsys, segmentPath(1)))
		}
		mustClose(t, l)
		return fsys, offs
	}
	wantCorrupted := func(t *testing.T, fsys vfs.FS, what string) {
		t.Helper()
		l, err := Open(fsys, dir, Options{SegmentSize: 1})
		if !errors.Is(err, loglayer.ErrDataCorrupted) {
			if err == nil {
				mustClose(t, l)
			}
			t.Fatalf("Open with %s = %v, want an error of corrupted data", what, err)
		}
	}

	t.Run("a changed byte in a frame that another frame follows", func(t *testing.T) {
		_, offs := build(t, payload(4))
		for off := offs[1]; off < offs[2]; off++ {
			fsys, _ := build(t, payload(4))
			flip(t, fsys, segmentPath(1), off)
			wantCorrupted(t, fsys, "a changed byte in the second frame")
		}
	})
	t.Run("a changed byte in the last frame", func(t *testing.T) {
		long := bytes.Repeat([]byte("y"), 3*sectorSize)
		for _, last := range [][]byte{payload(4), long} {
			_, offs := build(t, last)
			for off := offs[3]; off < offs[4]; off += max(1, (offs[4]-offs[3])/40) {
				fsys, _ := build(t, last)
				flip(t, fsys, segmentPath(1), off)
				wantCorrupted(t, fsys, "a changed byte in the last frame")
			}
		}
	})
	t.Run("a frame at the wrong LSN", func(t *testing.T) {
		fsys, offs := build(t, payload(4))
		header := make([]byte, frameHeaderSize)
		change(t, fsys, segmentPath(1), func(f vfs.File) error {
			if _, err := f.ReadAt(header, offs[3]); err != nil {
				return err
			}
			binary.LittleEndian.PutUint64(header[8:], 9)
			binary.LittleEndian.PutUint32(header[24:], checksum(header[:24]))
			_, err := f.WriteAt(header, offs[3])
			return err
		})
		wantCorrupted(t, fsys, "a last frame that starts at LSN 9")
	})
	t.Run("a changed byte in the segment header", func(t *testing.T) {
		for off := range int64(segmentHeaderSize) {
			fsys, _ := build(t, payload(4))
			flip(t, fsys, segmentPath(1), off)
			wantCorrupted(t, fsys, "a changed byte in the segment header")
		}
	})

	// buildSegments writes the entries 1 to 4 in four segments, with a
	// snapshot at LSN 1.
	buildSegments := func(t *testing.T) *vfs.Mem {
		t.Helper()
		fsys := vfs.NewMem()
		l := mustOpen(t, fsys, Options{SegmentSize: 1})
		appendCommitted(t, l, payloads(1, 4)...)
		if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 1, Data: []byte("state 1")}); err != nil {
			t.Fatalf("SaveSnapshot: %v", err)
		}
		mustClose(t, l)
		return fsys
	}
	t.Run("a changed byte in a segment before the last", func(t *testing.T) {
		fsys := buildSegments(t)
		flip(t, fsys, segmentPath(2), fileSize(t, fsys, segmentPath(2))-1)
		wantCorrupted(t, fsys, "a changed byte in the second segment")
	})
	t.Run("a segment before the last that ends in a torn frame", func(t *testing.T) {
		fsys := buildSegments(t)
		truncate(t, fsys, segmentPath(2), fileSize(t, fsys, segmentPath(2))-1)
		wantCorrupted(t, fsys, "a torn frame in the second segment")
	})
	t.Run("bytes after the frames of a segment before the last", func(t *testing.T) {
		fsys := buildSegments(t)
		writeAt(t, fsys, segmentPath(2), make([]byte, 10), fileSize(t, fsys, segmentPath(2)))
		wantCorrupted(t, fsys, "zeros after the frames of the second segment")
	})
	t.Run("a missing segment", func(t *testing.T) {
		fsys := buildSegments(t)
		if err := fsys.Remove(segmentPath(3)); err != nil {
			t.Fatal(err)
		}
		wantCorrupted(t, fsys, "no third segment")
	})
	t.Run("a missing segment after the snapshot", func(t *testing.T) {
		fsys := buildSegments(t)
		if err := fsys.Remove(segmentPath(2)); err != nil {
			t.Fatal(err)
		}
		wantCorrupted(t, fsys, "no segment for the entry after the snapshot")
	})
	t.Run("a missing first segment", func(t *testing.T) {
		fsys, _ := build(t, payload(4))
		if err := fsys.Rename(segmentPath(1), segmentPath(2)); err != nil {
			t.Fatal(err)
		}
		wantCorrupted(t, fsys, "a first segment at LSN 2 and no snapshot")
	})
	t.Run("a snapshot and no segment", func(t *testing.T) {
		fsys := buildSegments(t)
		for _, name := range segments(t, fsys) {
			if err := fsys.Remove(dir + "/" + name); err != nil {
				t.Fatal(err)
			}
		}
		wantCorrupted(t, fsys, "a snapshot and no segment")
	})
	t.Run("a snapshot after the last entry", func(t *testing.T) {
		fsys, _ := build(t, payload(4))
		s := statemachine.Snapshot{LSN: 6, Data: []byte("state 6")}
		if err := writeFile(fsys, dir+"/"+snapshotName, append(encodeSnapshotHeader(s), s.Data...)); err != nil {
			t.Fatal(err)
		}
		wantCorrupted(t, fsys, "a snapshot at LSN 6 and entries up to LSN 4")
	})
	t.Run("a changed byte in the snapshot file", func(t *testing.T) {
		size := fileSize(t, buildSegments(t), dir+"/"+snapshotName)
		for off := range size {
			fsys := buildSegments(t)
			flip(t, fsys, dir+"/"+snapshotName, off)
			wantCorrupted(t, fsys, "a changed byte in the snapshot file")
		}
	})
}

// TestOpenRefusesAnotherFormatVersion checks that Open refuses a segment and
// a snapshot of another format version, and that it does not take them for
// corrupted data.
func TestOpenRefusesAnotherFormatVersion(t *testing.T) {
	cases := []struct {
		name string
		path string
		// versionAt is the offset of the version, and crcAt the offset of
		// the checksum of the header.
		versionAt, crcAt int64
	}{
		{"a segment", segmentPath(1), 8, 28},
		{"a snapshot", dir + "/" + snapshotName, 8, 40},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := vfs.NewMem()
			l := mustOpen(t, fsys, Options{})
			appendCommitted(t, l, payload(1))
			if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 1}); err != nil {
				t.Fatal(err)
			}
			mustClose(t, l)
			header := make([]byte, c.crcAt)
			change(t, fsys, c.path, func(f vfs.File) error {
				if _, err := f.ReadAt(header, 0); err != nil {
					return err
				}
				binary.LittleEndian.PutUint64(header[c.versionAt:], formatVersion+1)
				crc := binary.LittleEndian.AppendUint32(nil, checksum(header))
				if _, err := f.WriteAt(header, 0); err != nil {
					return err
				}
				_, err := f.WriteAt(crc, c.crcAt)
				return err
			})
			_, err := Open(fsys, dir, Options{})
			if err == nil || errors.Is(err, loglayer.ErrDataCorrupted) || errors.Is(err, loglayer.ErrWriteFailed) {
				t.Fatalf("Open = %v, want an error that is not of corrupted data or of a failed write", err)
			}
			if !strings.Contains(err.Error(), "format version 2") {
				t.Errorf("the error %q does not give the format version", err)
			}
		})
	}
}

// TestOpenRefusesADirectoryThatIsOpen checks the lock on the directory.
func TestOpenRefusesADirectoryThatIsOpen(t *testing.T) {
	fsys := vfs.NewMem()
	mustOpen(t, fsys, Options{})
	if l, err := Open(fsys, dir, Options{}); err == nil {
		mustClose(t, l)
		t.Fatal("a second Open of the directory succeeded, want an error")
	} else if errors.Is(err, loglayer.ErrDataCorrupted) || errors.Is(err, loglayer.ErrWriteFailed) {
		t.Errorf("the second Open = %v, want an error that is not of corrupted data or of a failed write", err)
	}
}

// TestOpenNeedsAPlaceForTheDirectory checks the errors of a directory that
// Open cannot make.
func TestOpenNeedsAPlaceForTheDirectory(t *testing.T) {
	fsys := vfs.NewMem()
	if _, err := Open(fsys, "/no/wal", Options{}); err == nil {
		t.Error("Open in a directory whose parent does not exist succeeded, want an error")
	}
	if err := writeFile(fsys, dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(fsys, dir, Options{}); err == nil {
		t.Error("Open on a file succeeded, want an error")
	}
}

// TestWriteFailures checks that a failed write or sync comes back as an
// error of a failed write, and that the Log then takes no entry.
func TestWriteFailures(t *testing.T) {
	cases := []struct {
		name  string
		opts  Options
		op    string
		match func(string) bool
	}{
		{"a write of a frame", Options{}, opWrite, isSegment},
		{"a sync of a segment", Options{}, opSync, isSegment},
		{"the creation of a segment", Options{SegmentSize: 1}, opCreate, isSegment},
		{"the sync of a new segment", Options{SegmentSize: 1}, opSync, isSegment},
		{"the rename of a new segment", Options{SegmentSize: 1}, opRename, isSegment},
		{"the sync of the directory after a new segment", Options{SegmentSize: 1}, opSyncDir, anyPath},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &faults{}
			mem := vfs.NewMem()
			l := mustOpen(t, &hookFS{FS: mem, hook: f.hook}, c.opts)
			appendCommitted(t, l, payload(1))
			f.arm(c.op, c.match)
			lsn := mustAppend(t, l, payload(2))
			err := l.WaitCommitted(t.Context(), lsn)
			if !errors.Is(err, loglayer.ErrWriteFailed) || !errors.Is(err, errInjected) {
				t.Fatalf("WaitCommitted after the failure = %v, want an error of a failed write with the injected error", err)
			}
			if lsn, err := l.Append(t.Context(), payload(3)); !errors.Is(err, loglayer.ErrWriteFailed) {
				t.Errorf("Append after the failure = %d, %v, want an error of a failed write", lsn, err)
			}
			if got := l.CommittedLSN(); got != 1 {
				t.Errorf("CommittedLSN after the failure = %d, want 1", got)
			}
			checkCollected(t, collect(t, l), 0, nil, payloads(1, 1))
			if err := l.Close(); !errors.Is(err, loglayer.ErrWriteFailed) {
				t.Errorf("Close after the failure = %v, want an error of a failed write", err)
			}

			// The entry of the failed write may be on the disk. The entry
			// that was committed is.
			l = mustOpen(t, mem, c.opts)
			got := collect(t, l)
			if len(got.entries) < 1 || len(got.entries) > 2 {
				t.Fatalf("the WAL has %d entries after the failure, want 1 or 2", len(got.entries))
			}
			checkCollected(t, got, 0, nil, payloads(1, len(got.entries)))
		})
	}
}

// TestOpenWriteFailures checks that a failed write of Open comes back as an
// error of a failed write.
func TestOpenWriteFailures(t *testing.T) {
	// torn makes a WAL whose last frame is torn.
	torn := func(t *testing.T) *vfs.Mem {
		mem := vfs.NewMem()
		l := mustOpen(t, mem, Options{})
		appendCommitted(t, l, payloads(1, 2)...)
		mustClose(t, l)
		truncate(t, mem, segmentPath(1), fileSize(t, mem, segmentPath(1))-1)
		return mem
	}
	cases := []struct {
		name  string
		disk  func(t *testing.T) *vfs.Mem
		op    string
		match func(string) bool
	}{
		{"the creation of the first segment", func(*testing.T) *vfs.Mem { return vfs.NewMem() }, opCreate, isSegment},
		{"the sync of the directory", func(*testing.T) *vfs.Mem { return vfs.NewMem() }, opSyncDir, anyPath},
		{"the cut of a torn tail", torn, opTruncate, isSegment},
		{"the sync after the cut of a torn tail", torn, opSync, isSegment},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &faults{}
			f.arm(c.op, c.match)
			l, err := Open(&hookFS{FS: c.disk(t), hook: f.hook}, dir, Options{})
			if !errors.Is(err, loglayer.ErrWriteFailed) {
				if err == nil {
					mustClose(t, l)
				}
				t.Fatalf("Open = %v, want an error of a failed write", err)
			}
		})
	}
}

// TestSaveSnapshotWriteFailures checks that a failed write of the snapshot
// comes back as an error of a failed write, and that the Log goes on with the
// snapshot that it had.
func TestSaveSnapshotWriteFailures(t *testing.T) {
	for _, op := range []string{opCreate, opWrite, opSync, opRename} {
		t.Run(op, func(t *testing.T) {
			f := &faults{}
			mem := vfs.NewMem()
			l := mustOpen(t, &hookFS{FS: mem, hook: f.hook}, Options{})
			appendCommitted(t, l, payloads(1, 3)...)
			f.arm(op, isSnapshot)
			if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 2, Data: []byte("state 2")}); !errors.Is(err, loglayer.ErrWriteFailed) {
				t.Fatalf("SaveSnapshot = %v, want an error of a failed write", err)
			}
			f.disarm()
			appendCommitted(t, l, payload(4))
			checkCollected(t, collect(t, l), 0, nil, payloads(1, 4))
			// A second try writes the snapshot.
			if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 2, Data: []byte("state 2")}); err != nil {
				t.Fatalf("SaveSnapshot after the failure: %v", err)
			}
			mustClose(t, l)
			l = mustOpen(t, mem, Options{})
			checkCollected(t, collect(t, l), 2, []byte("state 2"), payloads(3, 4))
		})
	}
}

// TestReadFailures checks that a failed read of committed data comes back as
// an error of corrupted data.
func TestReadFailures(t *testing.T) {
	build := func(t *testing.T) *vfs.Mem {
		mem := vfs.NewMem()
		l := mustOpen(t, mem, Options{})
		appendCommitted(t, l, payloads(1, 3)...)
		if err := l.SaveSnapshot(statemachine.Snapshot{LSN: 1}); err != nil {
			t.Fatal(err)
		}
		mustClose(t, l)
		return mem
	}
	t.Run("Open reads a segment", func(t *testing.T) {
		f := &faults{}
		f.arm(opRead, isSegment)
		if _, err := Open(&hookFS{FS: build(t), hook: f.hook}, dir, Options{}); !errors.Is(err, loglayer.ErrDataCorrupted) || !errors.Is(err, errInjected) {
			t.Fatalf("Open = %v, want an error of corrupted data with the injected error", err)
		}
	})
	t.Run("Open reads the snapshot", func(t *testing.T) {
		f := &faults{}
		f.arm(opRead, isSnapshot)
		if _, err := Open(&hookFS{FS: build(t), hook: f.hook}, dir, Options{}); !errors.Is(err, loglayer.ErrDataCorrupted) || !errors.Is(err, errInjected) {
			t.Fatalf("Open = %v, want an error of corrupted data with the injected error", err)
		}
	})
	t.Run("Run reads a segment", func(t *testing.T) {
		f := &faults{}
		l := mustOpen(t, &hookFS{FS: build(t), hook: f.hook}, Options{})
		f.arm(opRead, isSegment)
		if _, err := tryCollect(t, l); !errors.Is(err, loglayer.ErrDataCorrupted) || !errors.Is(err, errInjected) {
			t.Fatalf("Run = %v, want an error of corrupted data with the injected error", err)
		}
	})
}

// TestRunReportsCorruptedData checks that Run checks the frames again when it
// reads them, and reports a frame that changed after Open as corrupted.
func TestRunReportsCorruptedData(t *testing.T) {
	t.Run("a changed byte", func(t *testing.T) {
		mem := vfs.NewMem()
		l := mustOpen(t, mem, Options{})
		appendCommitted(t, l, payloads(1, 3)...)
		flip(t, mem, segmentPath(1), fileSize(t, mem, segmentPath(1))-1)
		if _, err := tryCollect(t, l); !errors.Is(err, loglayer.ErrDataCorrupted) {
			t.Fatalf("Run = %v, want an error of corrupted data", err)
		}
	})
	t.Run("a segment that is gone", func(t *testing.T) {
		mem := vfs.NewMem()
		l := mustOpen(t, mem, Options{})
		appendCommitted(t, l, payloads(1, 3)...)
		if err := mem.Remove(segmentPath(1)); err != nil {
			t.Fatal(err)
		}
		if _, err := tryCollect(t, l); !errors.Is(err, loglayer.ErrDataCorrupted) {
			t.Fatalf("Run = %v, want an error of corrupted data", err)
		}
	})
}
