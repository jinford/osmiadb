package statemachine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/jinford/osmiadb/internal/storage/stream"
	"github.com/jinford/osmiadb/internal/version"
	"github.com/jinford/osmiadb/internal/vfs"
)

// ErrDataCorrupted is in the chain of an error of the State Machine that
// found that the disk does not hold what the State Machine made durable: the
// Table / State layer has lost writes up to the checkpoint, a segment of the
// Stream layer is shorter than the checkpoint says, or the checkpoint file is
// missing or fails its checksum. The State Machine does not skip or repair
// the data.
var ErrDataCorrupted = errors.New("the data of the state machine on the disk is not the data that it made durable")

// kindError is an error that matches a kind of error, such as
// ErrDataCorrupted, as well as its cause.
type kindError struct {
	kind error
	err  error
}

func (e *kindError) Error() string   { return e.err.Error() }
func (e *kindError) Unwrap() []error { return []error{e.kind, e.err} }

// corrupted marks err as data on the disk that is not what the State Machine
// made durable.
func corrupted(err error) error { return &kindError{kind: ErrDataCorrupted, err: err} }

// The directory that Open gets holds the checkpoint file and the two layers:
//
//	<dir>/checkpoint.meta  the checkpoint
//	<dir>/kv/              the Table / State layer
//	<dir>/streams/         the Stream layer
//
// The checkpoint file names the last checkpoint: its LSN, the leader time of
// the entry at that LSN, and the size of each segment of the Stream layer at
// that LSN. Checkpoint writes the file to a name that ends in .tmp, syncs it,
// renames it, and syncs the directory. So the file under its own name is
// always whole, and it changes from one checkpoint to the next at once.
const (
	checkpointName = "checkpoint.meta"
	tmpSuffix      = ".tmp"
)

// The checkpoint file has a header, an extension, and then one record for
// each segment of the Stream layer. All numbers are little endian. The
// extension holds bytes that another build can add, and that this build
// skips.
//
//	0   8 bytes  checkpointMagic
//	8   uint64   format version
//	16  uint64   LSN of the checkpoint
//	24  int64    leader time of the entry at that LSN: seconds since the Unix epoch
//	32  uint32   leader time: nanoseconds in the second
//	36  uint32   number of segments
//	40  uint32   size of the extension
//	44  uint32   CRC32C of the bytes 0 to 44, of the extension, and of the segments
//	48           the extension, and then the segments
//
// A segment is 24 bytes:
//
//	0   uint64   ID of the stream
//	8   uint64   position of the first event of the segment
//	16  uint64   size in bytes of the records of the segment
const (
	checkpointHeaderSize  = 48
	checkpointSegmentSize = 24
)

var checkpointMagic = [8]byte{'O', 'S', 'M', 'I', 'A', 'C', 'K', 'P'}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// checkpoint is the content of the checkpoint file. The zero checkpoint is
// the empty state.
type checkpoint struct {
	lsn        LSN
	leaderTime time.Time
	segments   []stream.Segment
}

// encode returns the bytes of the checkpoint file of c.
func (c checkpoint) encode() []byte {
	b := make([]byte, checkpointHeaderSize, checkpointHeaderSize+checkpointSegmentSize*len(c.segments))
	copy(b, checkpointMagic[:])
	binary.LittleEndian.PutUint64(b[8:], version.FormatVersion())
	binary.LittleEndian.PutUint64(b[16:], uint64(c.lsn))
	binary.LittleEndian.PutUint64(b[24:], uint64(c.leaderTime.Unix()))
	binary.LittleEndian.PutUint32(b[32:], uint32(c.leaderTime.Nanosecond()))
	binary.LittleEndian.PutUint32(b[36:], uint32(len(c.segments)))
	binary.LittleEndian.PutUint32(b[40:], 0)
	for _, seg := range c.segments {
		b = binary.LittleEndian.AppendUint64(b, seg.Stream)
		b = binary.LittleEndian.AppendUint64(b, seg.First)
		b = binary.LittleEndian.AppendUint64(b, uint64(seg.Size))
	}
	sum := crc32.Update(crc32.Checksum(b[:44], castagnoli), castagnoli, b[checkpointHeaderSize:])
	binary.LittleEndian.PutUint32(b[44:], sum)
	return b
}

// errFormatVersion is the error of a checkpoint file of another format
// version.
type errFormatVersion struct {
	version uint64
}

func (e *errFormatVersion) Error() string {
	return fmt.Sprintf("the checkpoint file has the format version %d, and this build reads only the format version %d", e.version, version.FormatVersion())
}

// decodeCheckpoint checks the bytes of a checkpoint file, and returns the
// checkpoint. The errors of bytes that are not a whole checkpoint file have
// ErrDataCorrupted in their chain.
func decodeCheckpoint(data []byte) (checkpoint, error) {
	if len(data) < checkpointHeaderSize {
		return checkpoint{}, corrupted(fmt.Errorf("the checkpoint file has %d bytes, fewer than the %d bytes of its header", len(data), checkpointHeaderSize))
	}
	if !bytes.Equal(data[:8], checkpointMagic[:]) {
		return checkpoint{}, corrupted(errors.New("the checkpoint file does not start with the magic bytes of a checkpoint"))
	}
	ext := uint64(binary.LittleEndian.Uint32(data[40:]))
	n := uint64(binary.LittleEndian.Uint32(data[36:]))
	if got, want := uint64(len(data)-checkpointHeaderSize), ext+n*checkpointSegmentSize; got != want {
		return checkpoint{}, corrupted(fmt.Errorf("the checkpoint file has %d bytes after its header, and its header says %d: an extension of %d bytes and %d segments", got, want, ext, n))
	}
	sum := crc32.Update(crc32.Checksum(data[:44], castagnoli), castagnoli, data[checkpointHeaderSize:])
	if sum != binary.LittleEndian.Uint32(data[44:]) {
		return checkpoint{}, corrupted(errors.New("the checksum of the checkpoint file does not match"))
	}
	if v := binary.LittleEndian.Uint64(data[8:]); v != version.FormatVersion() {
		return checkpoint{}, &errFormatVersion{version: v}
	}
	c := checkpoint{
		lsn:        LSN(binary.LittleEndian.Uint64(data[16:])),
		leaderTime: time.Unix(int64(binary.LittleEndian.Uint64(data[24:])), int64(binary.LittleEndian.Uint32(data[32:]))).UTC(),
	}
	for rest := data[checkpointHeaderSize+ext:]; len(rest) > 0; rest = rest[checkpointSegmentSize:] {
		c.segments = append(c.segments, stream.Segment{
			Stream: binary.LittleEndian.Uint64(rest),
			First:  binary.LittleEndian.Uint64(rest[8:]),
			Size:   int64(binary.LittleEndian.Uint64(rest[16:])),
		})
	}
	return c, nil
}

// readCheckpoint reads the checkpoint file in dir. found is false when dir
// has no checkpoint file.
func readCheckpoint(fsys vfs.FS, dir string) (c checkpoint, found bool, err error) {
	data, err := vfs.ReadFile(fsys, filepath.Join(dir, checkpointName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return checkpoint{}, false, nil
	case err != nil:
		return checkpoint{}, false, corrupted(fmt.Errorf("read the checkpoint file: %w", err))
	}
	c, err = decodeCheckpoint(data)
	if err != nil {
		return checkpoint{}, false, err
	}
	return c, true, nil
}

// writeCheckpoint replaces the checkpoint file in dir with c. The new file is
// durable when writeCheckpoint returns.
func writeCheckpoint(fsys vfs.FS, dir string, c checkpoint) (err error) {
	path := filepath.Join(dir, checkpointName)
	tmp := path + tmpSuffix
	if err := fsys.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the checkpoint file %s that a failed checkpoint left: %w", tmp, err)
	}
	f, err := fsys.Create(tmp)
	if err != nil {
		return fmt.Errorf("create the checkpoint file %s: %w", tmp, err)
	}
	closed := false
	defer func() {
		if !closed {
			if cerr := f.Close(); cerr != nil {
				err = errors.Join(err, fmt.Errorf("close the checkpoint file %s: %w", tmp, cerr))
			}
		}
	}()
	data := c.encode()
	if _, err := f.WriteAt(data, 0); err != nil {
		return fmt.Errorf("write %d bytes to the checkpoint file %s: %w", len(data), tmp, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync the checkpoint file %s: %w", tmp, err)
	}
	closed = true
	if err := f.Close(); err != nil {
		return fmt.Errorf("close the checkpoint file %s: %w", tmp, err)
	}
	if err := fsys.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename the checkpoint file %s: %w", tmp, err)
	}
	return syncDir(fsys, dir)
}

// syncDir makes the names in the directory dir durable.
func syncDir(fsys vfs.FS, dir string) error {
	d, err := fsys.OpenDir(dir)
	if err != nil {
		return fmt.Errorf("open the directory %s to sync it: %w", dir, err)
	}
	serr := d.Sync()
	cerr := d.Close()
	if serr != nil {
		return fmt.Errorf("sync the directory %s: %w", dir, serr)
	}
	if cerr != nil {
		return fmt.Errorf("close the directory %s after its sync: %w", dir, cerr)
	}
	return nil
}

// makeDir makes the directory dir and each parent that does not exist, and
// syncs the parent of each directory that it makes.
func makeDir(fsys vfs.FS, dir string) error {
	info, err := fsys.Stat(dir)
	switch {
	case err == nil && !info.IsDir():
		return fmt.Errorf("make the directory %s: a file that is not a directory has this name", dir)
	case err == nil:
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("make the directory %s: %w", dir, err)
	}
	parent := filepath.Dir(dir)
	if parent != dir {
		if err := makeDir(fsys, parent); err != nil {
			return err
		}
	}
	if err := fsys.Mkdir(dir); err != nil {
		return fmt.Errorf("make the directory %s: %w", dir, err)
	}
	return syncDir(fsys, parent)
}
