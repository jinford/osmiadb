package statemachine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/osmiadb/osmia/internal/diskerr"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/types/keyenc"
	"github.com/osmiadb/osmia/internal/vfs"
)

// ErrDataCorrupted is in the chain of an error of the State Machine that
// found that the disk does not hold what the State Machine made durable: the
// applied record or the end of a stream in the Table / State layer is not
// valid, or a stream of the Stream layer has fewer events than its end. The
// State Machine does not skip or repair the data. It is
// diskerr.ErrDataCorrupted, the mark of corrupted data of every layer on a
// disk. A failed write or sync of a checkpoint has the mark
// diskerr.ErrWriteFailed.
var ErrDataCorrupted = diskerr.ErrDataCorrupted

// The directory that Open gets holds the two layers:
//
//	<dir>/kv/       the Table / State layer, the root of the durable state
//	<dir>/streams/  the Stream layer
//
// The durable state of the Table / State layer names everything that a
// start needs: the applied record names the LSN and the leader time of the
// last entry in it, and the catalog version of the state, and the keys of the
// kind stream_end hold the end of each stream at that entry. The Stream layer holds the events up to those ends,
// and can hold more after a crash. No other file names a point of the state.

// root is the point at which the durable state of the two layers starts.
type root struct {
	// record names the last entry in the state.
	record
	// ends holds the end of each stream that has an event.
	ends map[uint64]uint64
}

// record is what an applied record names: the last entry in a state of the
// Table / State layer, and the catalog version of that state.
type record struct {
	// lsn is the LSN of the entry, and leaderTime is its leader time.
	lsn        logentry.LSN
	leaderTime time.Time
	// catalog is the catalog version of the state: the LSN of the last
	// entry up to lsn that changed the catalog. It is 0 when no entry did,
	// and after a start from a record that has no catalog version.
	catalog logentry.LSN
}

// readRoot reads the root of the durable state from tables, which has just
// opened, so that it holds its durable state.
func readRoot(tables kv.Store) (root, error) {
	var r root
	data, err := tables.Applied()
	if err != nil {
		return root{}, err
	}
	if r.record, err = decodeRecord(data); err != nil {
		return root{}, err
	}
	r.ends = map[uint64]uint64{}
	err = tables.Scan(keys.StreamEnd.Tag(), keys.StreamEnd.End(), func(key, value []byte) error {
		id, end, err := decodeStreamEnd(key, value)
		if err != nil {
			return err
		}
		r.ends[id] = end
		return nil
	})
	if err != nil {
		return root{}, err
	}
	return r, nil
}

// encode returns the applied record that names r.
func (r record) encode() ([]byte, error) {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(&internalv1.AppliedRecord{
		Lsn:            uint64(r.lsn),
		LeaderTime:     timestamppb.New(r.leaderTime),
		CatalogVersion: uint64(r.catalog),
	})
	if err != nil {
		return nil, fmt.Errorf("encode the applied record: %w", err)
	}
	return data, nil
}

// decodeRecord returns what the applied record data names, or the empty
// state before the first entry for no record. It fails, with
// ErrDataCorrupted in the chain, when the record is not valid.
func decodeRecord(data []byte) (record, error) {
	if data == nil {
		return record{}, nil
	}
	var msg internalv1.AppliedRecord
	if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, &msg); err != nil {
		return record{}, diskerr.Corrupted(fmt.Errorf("the applied record of the table / state layer is not valid: %w", err))
	}
	if err := msg.GetLeaderTime().CheckValid(); err != nil {
		return record{}, diskerr.Corrupted(fmt.Errorf("the applied record of the table / state layer at LSN %d has no valid leader time: %w", msg.GetLsn(), err))
	}
	if msg.GetCatalogVersion() > msg.GetLsn() {
		return record{}, diskerr.Corrupted(fmt.Errorf("the applied record of the table / state layer at LSN %d has the catalog version %d, after its LSN", msg.GetLsn(), msg.GetCatalogVersion()))
	}
	return record{lsn: logentry.LSN(msg.GetLsn()), leaderTime: msg.GetLeaderTime().AsTime(), catalog: logentry.LSN(msg.GetCatalogVersion())}, nil
}

// streamEndKey returns the key of the end of the stream id.
func streamEndKey(id logentry.StreamID) []byte {
	return keyenc.AppendUint(keys.StreamEnd.Tag(), uint64(id))
}

// streamEndValue returns the value of the key of the end of a stream: the
// end as 8 bytes, big endian.
func streamEndValue(end uint64) []byte { return binary.BigEndian.AppendUint64(nil, end) }

// decodeStreamEnd returns the stream and the end that a key of the end of a
// stream and its value hold. It fails, with ErrDataCorrupted in the chain,
// when they are not valid.
func decodeStreamEnd(key, value []byte) (uint64, uint64, error) {
	id, rest, err := keyenc.DecodeUint(key[len(keys.StreamEnd.Tag()):])
	if err == nil && len(rest) > 0 {
		err = fmt.Errorf("%d bytes follow the stream ID", len(rest))
	}
	if err != nil {
		return 0, 0, diskerr.Corrupted(fmt.Errorf("the key %x of the end of a stream is not valid: %w", key, err))
	}
	if len(value) != 8 {
		return 0, 0, diskerr.Corrupted(fmt.Errorf("the end of stream %d has %d bytes, and an end has 8", id, len(value)))
	}
	return id, binary.BigEndian.Uint64(value), nil
}

// The keys of the kind stream_end belong to the State Machine. A mutation
// that writes or deletes one is a defect of the leader: it would make the
// Table / State layer name another end of a stream than the Stream layer
// holds.

// checkKey reports why mutation i of n cannot write or delete key.
func checkKey(i, n int, key []byte) error {
	if bytes.HasPrefix(key, keys.StreamEnd.Tag()) {
		return fmt.Errorf("mutation %d of %d writes a key of the kind %s, which only the state machine writes", i, n, keys.StreamEnd.Name())
	}
	return nil
}

// checkRangeOfEnds reports why mutation i of n cannot delete the range r: it
// holds keys of the kind stream_end.
func checkRangeOfEnds(i, n int, r logentry.TableDeleteRange) error {
	if bytes.Compare(r.Lower, keys.StreamEnd.End()) < 0 && bytes.Compare(keys.StreamEnd.Tag(), r.Upper) < 0 {
		return fmt.Errorf("mutation %d of %d deletes a range that holds keys of the kind %s, which only the state machine writes", i, n, keys.StreamEnd.Name())
	}
	return nil
}

// syncDir makes the names in the directory dir durable.
func syncDir(fsys vfs.FS, dir string) error {
	d, err := fsys.OpenDir(dir)
	if err != nil {
		return diskerr.WriteFailed(fmt.Errorf("open the directory %s to sync it: %w", dir, err))
	}
	serr := d.Sync()
	cerr := d.Close()
	if serr != nil {
		return diskerr.WriteFailed(fmt.Errorf("sync the directory %s: %w", dir, serr))
	}
	if cerr != nil {
		return diskerr.WriteFailed(fmt.Errorf("close the directory %s after its sync: %w", dir, cerr))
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
		return diskerr.WriteFailed(fmt.Errorf("make the directory %s: %w", dir, err))
	}
	return syncDir(fsys, parent)
}
