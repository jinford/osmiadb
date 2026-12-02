package txn

import (
	"slices"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/testport"
)

// defectNoConflictCheck is the defect of the test-only build that makes the
// leader check no conflict on the rows that a transaction read, so that a
// transaction commits on rows that a later commit changed. The reads of the
// catalog still conflict.
const defectNoConflictCheck = "commit_without_conflict_check"

// Request returns the commit request of t. The caller calls it before Close,
// because it reads the snapshot.
//
// Request checks the preconditions of t on the snapshot, and adds what the
// checks read to the reads of the request. So when no entry after the
// snapshot wrote into those reads, the state at the commit gives the same
// answers. When a precondition does not hold, the request has no write, and
// failure is the error of the first one: that error stands only when what t
// read is still current. Request returns err when a check could not read
// the snapshot.
//
// The reads of the request are the reads of the statements and of the
// checks, and the definition of each table that a statement used. The drop
// of a table writes its definition, so a transaction that used the table
// conflicts with the drop. The writes of the request are the keys that t
// wrote. The ranges that t deleted are not in them: such a range is the keys
// of a table that t dropped, and a reader of those keys used the table.
//
// The mutations were built with the catalog of the snapshot. When t took an
// object ID, the request has the mark of the counter of the object IDs, so
// that the counter holds the highest ID at the commit.
func (t *Tx) Request() (req commitrequest.Request, failure, err error) {
	checks, failure, err := t.checkPreconditions()
	if err != nil {
		return commitrequest.Request{}, nil, err
	}
	lsn := t.snapshot.LSN()
	req = commitrequest.Request{Snapshot: lsn, Reads: t.conflictReads(checks), Catalog: lsn}
	if failure != nil {
		return req, failure, nil
	}
	keyList := t.writes.keys(nil, nil)
	req.Mutations, req.Writes = t.writes.mutations(keyList)
	req.ChangesCatalog = slices.ContainsFunc(keyList, func(k string) bool {
		kind, _ := keys.KindOf([]byte(k))
		return kind == keys.Descriptor || kind == keys.Name
	})
	if t.gaveIDs {
		req.Marks = []commitrequest.Mark{{Key: catalog.IDCounterKey(), Prefix: catalog.IDCounterPrefix(), Value: commitrequest.HighestObjectID}}
	}
	return req, nil, nil
}

// conflictReads returns the ranges that decide the conflicts of t: the reads
// of its statements, the reads of the checks of its preconditions, and the
// definition of each table that its statements used.
func (t *Tx) conflictReads(checks []Read) []commitrequest.Range {
	ranges := make([]commitrequest.Range, 0, len(t.reads.reads)+len(checks)+len(t.used))
	noRows := testport.Enabled && testport.Defect(defectNoConflictCheck)
	for _, reads := range [][]Read{t.reads.reads, checks} {
		for _, r := range reads {
			if noRows && r.Kind == keys.TableRow {
				continue
			}
			ranges = append(ranges, commitrequest.Range{Lower: r.Lower, Upper: r.Upper})
		}
	}
	for id := range t.used {
		ranges = append(ranges, commitrequest.Point(catalog.DescriptorKey(id)))
	}
	return ranges
}

// checkPreconditions checks the preconditions of t on the state at its
// snapshot. It returns the reads of the checks, and in failure the error of
// the first condition that does not hold. It returns err when a check could
// not read the state.
func (t *Tx) checkPreconditions() (reads []Read, failure, err error) {
	r := &recorder{state: t.snapshot}
	for _, p := range t.preconditions {
		r.step = p.Step
		if failure := p.Check(r); failure != nil {
			if r.err != nil {
				return nil, nil, r.err
			}
			return r.reads, failure, nil
		}
	}
	return r.reads, nil, nil
}

// recorder is the state that the preconditions of a transaction read. It
// reads the snapshot, and keeps the reads of the checks. Its record has no
// limit of its size: the preconditions read a few keys of the catalog.
type recorder struct {
	state Snapshot
	step  int
	reads []Read
	// err is the first failure to read the state.
	err error
}

func (r *recorder) Get(key []byte) ([]byte, bool, error) {
	r.reads = append(r.reads, pointRead(r.step, key))
	value, found, err := r.state.Get(key)
	if err != nil {
		return nil, false, r.failed(err)
	}
	return value, found, nil
}

func (r *recorder) Scan(lower, upper []byte, fn func(key, value []byte) error) error {
	r.reads = append(r.reads, spanRead(r.step, lower, upper))
	failed := false
	err := r.state.Scan(lower, upper, func(key, value []byte) error {
		if err := fn(key, value); err != nil {
			failed = true
			return err
		}
		return nil
	})
	if err != nil && !failed {
		return r.failed(err)
	}
	return err
}

// failed keeps err as the failure to read the state, and returns it.
func (r *recorder) failed(err error) error {
	if r.err == nil {
		r.err = err
	}
	return err
}
