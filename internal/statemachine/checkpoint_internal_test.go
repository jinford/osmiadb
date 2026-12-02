package statemachine

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/storage/stream"
	"github.com/osmiadb/osmia/internal/vfs"
)

func TestCheckpointEncodingKeepsEachField(t *testing.T) {
	cases := []checkpoint{
		{},
		{
			lsn:        7,
			leaderTime: time.Date(2026, 11, 30, 9, 0, 0, 123456789, time.UTC),
			segments:   []stream.Segment{{Stream: 1, First: 0, Size: 28}, {Stream: 1, First: 2, Size: 14}, {Stream: 9, First: 0, Size: 0}},
		},
	}
	for _, want := range cases {
		got, err := decodeCheckpoint(want.encode())
		if err != nil {
			t.Fatalf("decode the checkpoint at LSN %d: %v", want.lsn, err)
		}
		if got.lsn != want.lsn || !got.leaderTime.Equal(want.leaderTime) || len(got.segments) != len(want.segments) {
			t.Fatalf("decode gave %+v, want %+v", got, want)
		}
		for i := range want.segments {
			if got.segments[i] != want.segments[i] {
				t.Errorf("segment %d is %+v, want %+v", i, got.segments[i], want.segments[i])
			}
		}
	}
}

// TestCheckpointSkipsTheExtension decodes a checkpoint file whose header has
// an extension, as a later build can write.
func TestCheckpointSkipsTheExtension(t *testing.T) {
	want := checkpoint{lsn: 3, segments: []stream.Segment{{Stream: 2, First: 0, Size: 14}}}
	b := want.encode()
	ext := []byte("a later field")
	b = append(b[:checkpointHeaderSize:checkpointHeaderSize], append(ext, b[checkpointHeaderSize:]...)...)
	binary.LittleEndian.PutUint32(b[40:], uint32(len(ext)))
	seal(b)
	got, err := decodeCheckpoint(b)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.lsn != 3 || len(got.segments) != 1 || got.segments[0] != want.segments[0] {
		t.Errorf("decode gave %+v, want %+v", got, want)
	}
}

// seal writes the checksum of the checkpoint file b.
func seal(b []byte) {
	binary.LittleEndian.PutUint32(b[44:], crc32.Update(crc32.Checksum(b[:44], castagnoli), castagnoli, b[checkpointHeaderSize:]))
}

// TestOpenRefusesACheckpointOfAnotherFormatVersion checks that a whole
// checkpoint file of another format version fails Open with an error that
// does not report corrupted data.
func TestOpenRefusesACheckpointOfAnotherFormatVersion(t *testing.T) {
	fsys := vfs.NewMem()
	if err := makeDir(fsys, "state"); err != nil {
		t.Fatal(err)
	}
	b := checkpoint{}.encode()
	binary.LittleEndian.PutUint64(b[8:], 2)
	seal(b)
	f, err := fsys.Create("state/" + checkpointName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(b, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = Open(fsys, "state", Options{Clock: clock.Real{}})
	var fv *errFormatVersion
	if !errors.As(err, &fv) || errors.Is(err, ErrDataCorrupted) {
		t.Errorf("Open returned %v, want the error of the format version, without %v", err, ErrDataCorrupted)
	}
}

// TestOpenRefusesATableLayerBehindTheCheckpoint makes the checkpoint name an
// LSN after the applied record of the Table / State layer, as a disk that
// lost a flush of the layer leaves. Open fails with ErrDataCorrupted.
func TestOpenRefusesATableLayerBehindTheCheckpoint(t *testing.T) {
	fsys := vfs.NewMem()
	m, err := Open(fsys, "state", Options{Clock: clock.Real{}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := logentry.EncodeEntry(logentry.Entry{LeaderTime: time.Unix(1, 0).UTC(), Mutations: []logentry.Mutation{logentry.TablePut{Key: []byte("a"), Value: []byte("1")}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(1, data); err != nil {
		t.Fatal(err)
	}
	segments := m.streams.Segments()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckpoint(fsys, "state", checkpoint{lsn: 2, leaderTime: time.Unix(1, 0).UTC(), segments: segments}); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(fsys, "state", Options{Clock: clock.Real{}}); !errors.Is(err, ErrDataCorrupted) {
		t.Errorf("Open returned %v, want an error with %v", err, ErrDataCorrupted)
	}
}
