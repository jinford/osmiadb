package queryprocessor

import (
	"reflect"
	"sync"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// countingStorage is the State Machine as the Query Processor asks it, which
// counts the reads of single keys of the kinds of the catalog in its views.
// When next holds a view, the next View returns it instead of a new one.
type countingStorage struct {
	Storage

	mu      sync.Mutex
	catalog int
	next    View
}

// countCatalog counts the reads of the catalog from now on.
func countCatalog(l *Processor) *countingStorage {
	s := &countingStorage{Storage: l.storage}
	l.storage = s
	return s
}

// reads returns the number of the reads of the catalog since the last call.
func (s *countingStorage) reads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.catalog
	s.catalog = 0
	return n
}

func (s *countingStorage) View() (View, error) {
	s.mu.Lock()
	next := s.next
	s.next = nil
	s.mu.Unlock()
	if next != nil {
		return countingView{View: next, s: s}, nil
	}
	v, err := s.Storage.View()
	if err != nil {
		return nil, err
	}
	return countingView{View: v, s: s}, nil
}

// countingView is a view of a countingStorage.
type countingView struct {
	View
	s *countingStorage
}

func (v countingView) Get(key []byte) ([]byte, bool, error) {
	if k, found := keys.KindOf(key); found && k.Catalog() {
		v.s.mu.Lock()
		v.s.catalog++
		v.s.mu.Unlock()
	}
	return v.View.Get(key)
}

// A statement on a table whose definition did not change decodes no
// definition: after the first statement of a catalog version used the table,
// the queries, the writes of rows, and their commits read no key of the
// catalog to run their statements. A change of the catalog makes a new
// version, whose first statement on the table decodes the definition again.
func TestAStatementOnAnUnchangedTableDecodesNoDefinition(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, step(createT))
	s := countCatalog(l)
	batch(t, l, step("INSERT INTO t (id, name, ok) VALUES (1, 'a', NULL)"))
	if n := s.reads(); n == 0 {
		t.Fatal("the first statement on t in the catalog version read no key of the catalog")
	}

	query(t, l, "SELECT * FROM t")
	tx := begin(t, l)
	runIn(t, tx,
		step("INSERT INTO t (id, name, ok) VALUES (2, 'b', NULL)"),
		step("UPDATE t SET ok = true WHERE id = 1"),
		step("DELETE FROM t WHERE id = 2"),
		step("SELECT * FROM t"))
	if n := s.reads(); n != 0 {
		t.Errorf("the statements on t read %d keys of the catalog after the first statement of the version, want none", n)
	}
	batch(t, l, step("INSERT INTO t (id, name, ok) VALUES (3, 'c', NULL)"))
	// The commit of the batch checks on its snapshot that t still exists:
	// one read of the definition of t, which it does not decode.
	if n := s.reads(); n != 1 {
		t.Errorf("a batch that wrote rows of t read %d keys of the catalog, want 1: the check that t exists", n)
	}
	checkRows(t, "t after the writes of rows", query(t, l, "SELECT * FROM t"), [][]types.Value{
		{i64(1), str("a"), types.Null()},
		{i64(3), str("c"), types.Null()},
	})
	if n := s.reads(); n != 0 {
		t.Errorf("a query after commits of rows read %d keys of the catalog, want none: rows do not change the catalog version", n)
	}

	batch(t, l, step("CREATE TABLE u (id INT64, PRIMARY KEY (id))"))
	s.reads()
	query(t, l, "SELECT * FROM t")
	if n := s.reads(); n == 0 {
		t.Error("the first statement on t after a change of the catalog read no key of the catalog")
	}
}

// A statement reads the definitions of the catalog version of its own
// snapshot, also when the Query Processor already decoded a newer version.
// t is dropped and created again with other columns. A transaction that
// took its snapshot before, and a query whose view is from before, read the
// old definition and the old rows; a new query reads the new ones. So a
// snapshot never gives the data of one LSN with the definitions of another.
func TestAStatementReadsTheDefinitionsOfItsOwnSnapshot(t *testing.T) {
	e := newEnv(t, true)
	l := e.start(t, &fixedClock{t0})
	batch(t, l, step(createT))
	batch(t, l, step("INSERT INTO t (id, name, ok) VALUES (1, 'a', NULL)"))
	query(t, l, "SELECT * FROM t")
	before := begin(t, l)
	s := countCatalog(l)
	oldView, err := s.Storage.View()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The query that takes the old view closes it. When the test ends
		// before, the view is still here.
		if s.next != nil {
			if err := s.next.Close(); err != nil {
				t.Error(err)
			}
		}
	})

	batch(t, l, step("DROP TABLE t"), step("CREATE TABLE t (id INT64, n INT64, PRIMARY KEY (id))"))
	batch(t, l, step("INSERT INTO t (id, n) VALUES (1, 5)"))
	checkNew := func(what string, res exec.Result) {
		t.Helper()
		columns := []exec.Column{{Name: "id", Type: types.Of(types.Int64)}, {Name: "n", Type: types.Of(types.Int64)}}
		if rows := [][]types.Value{{i64(1), i64(5)}}; !reflect.DeepEqual(res.Columns, columns) || !reflect.DeepEqual(res.Rows, rows) {
			t.Errorf("%s = %+v, want the columns %+v and the rows %+v", what, res, columns, rows)
		}
	}
	checkNew("t in the new version", query(t, l, "SELECT * FROM t"))

	oldRows := [][]types.Value{{i64(1), str("a"), types.Null()}}
	res := runIn(t, before, step("SELECT * FROM t"))
	checkRows(t, "t in the transaction that took its snapshot before the change", res[0], oldRows)

	s.mu.Lock()
	s.next = oldView
	s.mu.Unlock()
	checkRows(t, "t in a query whose view is from before the change", query(t, l, "SELECT * FROM t"), oldRows)
	checkNew("t in a query after it", query(t, l, "SELECT * FROM t"))
}

// The Query Processor keeps the decoded catalog of the newest catalog
// version, and of each version that a live snapshot holds.
func TestTheQueryProcessorKeepsTheVersionsThatLiveSnapshotsHold(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, step(createT))
	query(t, l, "SELECT * FROM t")
	if n := l.CatalogVersions(); n != 1 {
		t.Fatalf("after a query, the Query Processor keeps %d catalog versions, want 1", n)
	}
	held := begin(t, l)
	batch(t, l, step("CREATE TABLE u (id INT64, PRIMARY KEY (id))"))
	query(t, l, "SELECT * FROM u")
	if n := l.CatalogVersions(); n != 2 {
		t.Errorf("while a transaction holds the old version, the Query Processor keeps %d catalog versions, want 2", n)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if n := l.CatalogVersions(); n != 1 {
		t.Errorf("after the end of the transaction, the Query Processor keeps %d catalog versions, want 1", n)
	}
}
