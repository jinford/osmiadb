package txn

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/leakcheck"
	"github.com/osmiadb/osmia/internal/logentry"
	qpcatalog "github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/storage/kv"
)

func TestMain(m *testing.M) { os.Exit(leakcheck.Run(m)) }

// memSnapshot is a snapshot in memory. Its Check returns expired. It counts
// its reads of single keys in gets.
type memSnapshot struct {
	lsn     logentry.LSN
	values  map[string][]byte
	expired error
	catalog *qpcatalog.Version
	gets    int
}

// newSnapshot returns a snapshot at lsn with the keys of kv, each with its
// value. Its catalog version is 0, in a Versions of its own.
func newSnapshot(lsn logentry.LSN, kv ...string) *memSnapshot {
	s := &memSnapshot{lsn: lsn, values: map[string][]byte{}, catalog: qpcatalog.NewVersions().Take(0)}
	for i := 0; i < len(kv); i += 2 {
		s.values[kv[i]] = []byte(kv[i+1])
	}
	return s
}

func (s *memSnapshot) Get(key []byte) ([]byte, bool, error) {
	s.gets++
	v, ok := s.values[string(key)]
	return v, ok, nil
}

func (s *memSnapshot) Catalog() *qpcatalog.Version { return s.catalog }

func (s *memSnapshot) Scan(lower, upper []byte, fn func(key, value []byte) error) error {
	var keys []string
	for k := range s.values {
		if k >= string(lower) && (upper == nil || k < string(upper)) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if err := fn([]byte(k), s.values[k]); err != nil {
			return err
		}
	}
	return nil
}

func (s *memSnapshot) LSN() logentry.LSN { return s.lsn }
func (s *memSnapshot) Check() error      { return s.expired }
func (s *memSnapshot) Close() error      { return nil }

// counter gives the object IDs after the highest one.
type counter struct{ highest uint64 }

func (c *counter) NewObjectID() (uint64, error) {
	c.highest++
	return c.highest, nil
}

// wantReason fails the test when err is not the error want of the list.
func wantReason(t *testing.T, what string, err error, want reasons.Error) {
	t.Helper()
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok || e.Reason() != want {
		t.Errorf("%s = %v, want the error %s", what, err, want.Reason())
	}
}

// TestTheSizesOfTheWritesAndTheReadsHaveLimits fills the writes and the
// record of the reads of transactions up to their limits. A transaction at
// a limit goes on. One byte more fails with TX_TOO_LARGE, also at each later
// read. A write counts its key and its value, a write again at a key counts
// only its last value, and a delete counts its key.
func TestTheSizesOfTheWritesAndTheReadsHaveLimits(t *testing.T) {
	probe := catalog.NameKey(catalog.PublicID, "probe")

	b := newBuffer()
	b.put([]byte("key"), []byte("value"))
	b.put([]byte("key"), []byte("v"))
	b.del([]byte("gone"))
	if b.size != len("key")+len("v")+len("gone") {
		t.Errorf("the size of the writes is %d, want %d", b.size, len("key")+len("v")+len("gone"))
	}

	key := catalog.NameKey(catalog.PublicID, "big")
	for _, over := range []int{0, 1} {
		tx := New(newSnapshot(1), &counter{})
		tx.Put(key, make([]byte, maxWriteBytes-len(key)+over))
		_, _, err := tx.Get(probe)
		if over == 0 && (err != nil || tx.Failed() != nil) {
			t.Errorf("a read after writes of %d bytes = %v, want nil", maxWriteBytes, err)
		}
		if over == 1 {
			wantReason(t, "a read after writes of one byte over the limit", err, reasons.TxTooLarge)
			_, _, err = tx.Lookup(probe)
			wantReason(t, "a second read after writes of one byte over the limit", err, reasons.TxTooLarge)
		}
		tx.Delete(key)
		if over == 1 {
			wantReason(t, "the failure after a delete brings the writes under the limit", tx.Failed(), reasons.TxTooLarge)
		}
	}

	for _, over := range []int{0, 1} {
		tx := New(newSnapshot(1), &counter{})
		// One range, and then reads of one key up to the limit. A second
		// read of a key counts again.
		lower, upper := catalog.NamePrefix(catalog.PublicID), catalog.NamePrefix(catalog.PublicID+1)
		err := tx.Scan(lower, upper, func(_, _ []byte) error { return nil })
		size := len(lower) + len(upper)
		empty := len(catalog.NameKey(catalog.PublicID, ""))
		for err == nil && size < maxReadBytes+over {
			k := catalog.NameKey(catalog.PublicID, strings.Repeat("a", min(1000, maxReadBytes+over-size-empty)))
			_, _, err = tx.Get(k)
			size += len(k)
		}
		if size != maxReadBytes+over {
			t.Fatalf("the reads add up to %d bytes, want %d", size, maxReadBytes+over)
		}
		if over == 0 && (err != nil || tx.reads.size != maxReadBytes) {
			t.Errorf("reads of %d bytes = %v, with the record of %d bytes, want nil", maxReadBytes, err, tx.reads.size)
		}
		if over == 1 {
			wantReason(t, "reads of one byte over the limit", err, reasons.TxTooLarge)
			err = tx.Scan(lower, upper, func(_, _ []byte) error { return nil })
			wantReason(t, "a scan after reads of one byte over the limit", err, reasons.TxTooLarge)
		}
	}
}

// A scan of a transaction checks the limit of its snapshot again after
// each scanCheckKeys keys. The snapshot passes the limit during the scan, so
// the scan stops at the next check, and the later reads fail too. A scan
// whose snapshot stays within the limit reads every key.
func TestAScanStopsWhenItsTransactionPassesTheLimit(t *testing.T) {
	const keys = 3 * scanCheckKeys
	expired := dberr.New(reasons.SnapshotExpired, "the transaction held its snapshot past the limit")
	for _, c := range []struct {
		name   string
		passes bool
		// want is the number of the keys that the scan passes.
		want int
	}{
		{"within the limit", false, keys},
		{"past the limit", true, scanCheckKeys},
	} {
		s := newSnapshot(1)
		for i := range keys {
			s.values[fmt.Sprintf("k%05d", i)] = []byte("v")
		}
		tx := New(s, &counter{})
		passed := 0
		err := tx.Scan([]byte("k"), []byte("l"), func(_, _ []byte) error {
			if passed++; passed == 10 && c.passes {
				s.expired = expired
			}
			return nil
		})
		if passed != c.want {
			t.Errorf("a scan %s passed %d keys, want %d", c.name, passed, c.want)
		}
		if c.passes {
			wantReason(t, "the scan past the limit", err, reasons.SnapshotExpired)
			_, _, err := tx.Get([]byte("k00000"))
			wantReason(t, "a Get after the scan past the limit", err, reasons.SnapshotExpired)
		} else if err != nil {
			t.Errorf("the scan %s = %v, want nil", c.name, err)
		}
	}
}

// keyIs is a precondition that holds when the state has the value want at
// key.
type keyIs struct {
	key, want []byte
}

func (p keyIs) Check(state kv.Reader) error {
	value, found, err := state.Get(p.key)
	if err != nil {
		return err
	}
	if !found || !bytes.Equal(value, p.want) {
		return errPreconditionFailed
	}
	return nil
}

var errPreconditionFailed = errors.New("the precondition does not hold")

// points returns the point range of each key.
func points(keys ...[]byte) []commitrequest.Range {
	rs := make([]commitrequest.Range, len(keys))
	for i, k := range keys {
		rs[i] = commitrequest.Point(k)
	}
	return rs
}

// The request of a transaction reads what its statements read, what the
// checks of its preconditions read on the snapshot, and the definition of
// each table that it used. It writes the point of each key that it wrote,
// and not the ranges that it deleted. It marks the counter of the object IDs
// when it took an ID, and changes the catalog when it wrote a name or a
// definition. A precondition that does not hold makes the request one with
// no write, with the failure of the precondition.
func TestTheRequestHoldsTheReadsTheWritesAndTheMarks(t *testing.T) {
	read := catalog.NameKey(catalog.PublicID, "read")
	checked := catalog.NameKey(catalog.PublicID, "checked")
	row := []byte("\x7frow")
	for _, c := range []struct {
		name string
		// holds is false for a precondition that does not hold.
		holds bool
		// newObject is true for a transaction that takes an ID and writes a
		// definition.
		newObject bool
	}{
		{"a write of a row", true, false},
		{"a new object", true, true},
		{"a precondition that does not hold", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSnapshot(7, string(checked), "yes")
			s.catalog = qpcatalog.NewVersions().Take(5)
			tx := New(s, &counter{highest: 40})
			if _, _, err := tx.Get(read); err != nil {
				t.Fatal(err)
			}
			tx.UseTable(9)
			want := []byte("yes")
			if !c.holds {
				want = []byte("no")
			}
			tx.Require(keyIs{key: checked, want: want})
			tx.Put(row, []byte("v"))
			tx.DeleteRange([]byte("\x7fa"), []byte("\x7fb"))
			var descriptor []byte
			if c.newObject {
				id, err := tx.NewObjectID()
				if err != nil || id != 41 {
					t.Fatalf("NewObjectID = %d, %v, want 41", id, err)
				}
				descriptor = catalog.DescriptorKey(id)
				tx.Put(descriptor, []byte("d"))
			}
			req, failure, err := tx.Request()
			if err != nil {
				t.Fatal(err)
			}
			wantReads := points(read, checked, catalog.DescriptorKey(9))
			if !slices.EqualFunc(req.Reads, wantReads, sameRange) || req.Snapshot != 7 || req.Catalog != 5 {
				t.Errorf("the request reads %v at LSN %d with the catalog version %d, want %v at LSN 7 with the catalog version of the snapshot, 5", req.Reads, req.Snapshot, req.Catalog, wantReads)
			}
			if !c.holds {
				if !errors.Is(failure, errPreconditionFailed) || !req.NoWrite() || len(req.Writes) != 0 {
					t.Errorf("the request with a failed precondition has the failure %v and %d mutations, %d marks, %d writes, want the failure and no write", failure, len(req.Mutations), len(req.Marks), len(req.Writes))
				}
				return
			}
			if failure != nil {
				t.Fatalf("the request has the failure %v, want none", failure)
			}
			written := [][]byte{row}
			if c.newObject {
				written = [][]byte{descriptor, row}
			}
			if !slices.EqualFunc(req.Writes, points(written...), sameRange) {
				t.Errorf("the request writes %v, want the points of %q", req.Writes, written)
			}
			if n := len(req.Mutations); n != len(written)+1 {
				t.Errorf("the request has %d mutations, want the delete of the range and %d writes", n, len(written))
			}
			wantMarks := 0
			if c.newObject {
				wantMarks = 1
			}
			if len(req.Marks) != wantMarks || req.ChangesCatalog != c.newObject {
				t.Errorf("the request has the marks %v and changes the catalog %t, want %d marks and %t", req.Marks, req.ChangesCatalog, wantMarks, c.newObject)
			}
			if c.newObject {
				m := req.Marks[0]
				if !bytes.Equal(m.Key, catalog.IDCounterKey()) || !bytes.Equal(m.Prefix, catalog.IDCounterPrefix()) || m.Value != commitrequest.HighestObjectID {
					t.Errorf("the mark is %+v, want the highest object ID at the id_counter key", m)
				}
			}
		})
	}
}

// sameRange reports whether a and b are the same range.
func sameRange(a, b commitrequest.Range) bool {
	return bytes.Equal(a.Lower, b.Lower) && bytes.Equal(a.Upper, b.Upper) && (a.Upper == nil) == (b.Upper == nil)
}
