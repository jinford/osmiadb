package queryprocessor

import (
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/statemachine"
)

// The indexed table of the tests: a tenant column, a column that allows
// NULL, and an Array column, with an index of each, created in the batch
// that creates the table, after its first rows.
var createDocsDDL = []Step{
	step("CREATE TABLE docs (id INT64, s Nullable(STRING), tags Array(STRING), tn STRING, PRIMARY KEY (id)) TENANT BY tn"),
	step("CREATE INDEX by_s ON docs (s DESC, id)"),
	step("CREATE INDEX by_tags ON docs (tags, s)"),
}

func seedDocs(t *testing.T, l *Processor) {
	t.Helper()
	for _, c := range []struct {
		tn, sql string
	}{
		{"t1", "INSERT INTO docs (id, s, tags) VALUES (1, 'a', ARRAY['x', 'y', 'x']), (3, 'b', ARRAY['z'])"},
		{"t2", "INSERT INTO docs (id, s, tags) VALUES (2, NULL, ARRAY[]), (4, 'a', ARRAY['y'])"},
	} {
		tn, err := tenant.Parse(c.tn, "the tenant of the test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.ExecuteTx(t.Context(), tn, []Step{step(c.sql)}, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// docEntries returns the keys of the index entries of the table docs in
// state, and the keys of the entries that its rows give.
func docEntries(t *testing.T, state kv.Reader) (got, want []string) {
	t.Helper()
	return tableEntries(t, state, "docs")
}

// tableEntries returns the keys of the index entries of the table name in
// state, and the keys of the entries that its rows give.
func tableEntries(t *testing.T, state kv.Reader, name string) (got, want []string) {
	t.Helper()
	def := definitionIn(t, state, name)
	span := keyspace.IndexEntryGroupSpan(uint64(def.ID))
	got = keysIn(t, state, span.Start, span.End)
	tbl := access.Table{Def: def, Name: "public." + name}
	rows := keyspace.TableRowGroupSpan(uint64(def.ID))
	err := state.Scan(rows.Start, rows.End, func(key, value []byte) error {
		values, err := tbl.DecodeRow(key, value)
		if err != nil {
			return err
		}
		keys, err := tbl.EntryKeys(values)
		if err != nil {
			return err
		}
		for _, k := range keys {
			want = append(want, string(k))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	return got, want
}

// checkDocEntries fails the test when the index entries of docs in state
// are not the entries of its rows.
func checkDocEntries(t *testing.T, when string, state kv.Reader) {
	t.Helper()
	got, want := docEntries(t, state)
	if len(want) == 0 {
		t.Fatalf("%s: the rows of docs give no entry", when)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s: the index entries of docs are\n%x\nwant the entries of its rows\n%x", when, got, want)
	}
}

// CREATE INDEX on a table of its batch writes the entries of the rows that
// the batch wrote before it, and each later INSERT, UPDATE, and DELETE
// keeps the entries of each index in step with the rows, also in later
// batches. The definition holds the indexes.
func TestTheIndexesOfATableFollowItsRows(t *testing.T) {
	e := newEnv(t, true)
	l := startLeader(t, e)
	batch(t, l, createDocsDDL...)
	seedDocs(t, l)
	checkDocEntries(t, "after seeding docs", lastState(t, e))
	def := definitionIn(t, lastState(t, e), "docs")
	if want := []catalog.Index{
		{ID: 1, Name: "by_s", Columns: []catalog.IndexColumn{{ID: 2, Descending: true}, {ID: 1}}, KeyVersion: catalog.KeyVersion1},
		{ID: 2, Name: "by_tags", Columns: []catalog.IndexColumn{{ID: 3}, {ID: 2}}, KeyVersion: catalog.KeyVersion1},
	}; !slices.EqualFunc(def.Indexes, want, func(a, b catalog.Index) bool {
		return a.ID == b.ID && a.Name == b.Name && slices.Equal(a.Columns, b.Columns) && a.KeyVersion == b.KeyVersion
	}) || def.MaxIndexID != 2 {
		t.Errorf("the definition has the indexes %+v and the highest index ID %d, want %+v and 2", def.Indexes, def.MaxIndexID, want)
	}
	for _, c := range []struct {
		tn, sql string
	}{
		{"t1", "UPDATE docs SET s = 'c' WHERE id = 1"},
		{"t2", "UPDATE docs SET tags = ARRAY['x', 'w'] WHERE id >= 2"},
		{"t1", "UPDATE docs SET id = id + 10"},
		{"t2", "DELETE FROM docs WHERE id = 2"},
		{"t1", "INSERT INTO docs (id, s, tags) SELECT id + 100, s, tags FROM docs"},
	} {
		tn, err := tenant.Parse(c.tn, "the tenant of the test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.ExecuteTx(t.Context(), tn, []Step{step(c.sql)}, nil, nil); err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		checkDocEntries(t, "after "+c.sql, lastState(t, e))
	}
}

// TRUNCATE TABLE ... FOR TENANT and PURGE TENANT remove the index entries of
// the rows of their tenant, and TRUNCATE TABLE and DROP TABLE remove every
// index entry of the table.
func TestTheDeletesOfRowsRemoveTheirIndexEntries(t *testing.T) {
	e := newEnv(t, true)
	l := startLeader(t, e)
	batch(t, l, createDocsDDL...)
	seedDocs(t, l)
	id := definitionIn(t, lastState(t, e), "docs").ID
	span := keyspace.IndexEntryGroupSpan(uint64(id))
	tenantOf := func(key string) string {
		_, _, kt, _, err := keyspace.DecodeIndexEntryPrefix([]byte(key), true)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := kt.ID()
		return s
	}
	t1, err := tenant.Parse("t1", "the tenant of the test")
	if err != nil {
		t.Fatal(err)
	}
	t2, err := tenant.Parse("t2", "the tenant of the test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.ExecuteTx(t.Context(), t1, []Step{step("TRUNCATE TABLE docs FOR TENANT 't1'")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	left := keysIn(t, lastState(t, e), span.Start, span.End)
	if len(left) == 0 || slices.ContainsFunc(left, func(k string) bool { return tenantOf(k) == "t1" }) {
		t.Errorf("after TRUNCATE TABLE ... FOR TENANT 't1', the index entries are %x, want the entries of t2 alone", left)
	}
	checkDocEntries(t, "after TRUNCATE TABLE ... FOR TENANT", lastState(t, e))
	if _, err := l.ExecuteTx(t.Context(), t2, []Step{step("PURGE TENANT 't2'")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if left := keysIn(t, lastState(t, e), span.Start, span.End); len(left) != 0 {
		t.Errorf("after PURGE TENANT of the last tenant, the index entries are %x, want none", left)
	}
	seedDocs(t, l)
	if left := keysIn(t, lastState(t, e), span.Start, span.End); len(left) == 0 {
		t.Fatal("before TRUNCATE TABLE, the table has no index entry")
	}
	if _, err := l.ExecuteTx(t.Context(), t1, []Step{step("TRUNCATE TABLE docs")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ExecuteTx(t.Context(), t2, []Step{step("TRUNCATE TABLE docs")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if left := keysIn(t, lastState(t, e), span.Start, span.End); len(left) != 0 {
		t.Errorf("after TRUNCATE TABLE of both tenants, the index entries are %x, want none", left)
	}
	seedDocs(t, l)
	if left := keysIn(t, lastState(t, e), span.Start, span.End); len(left) == 0 {
		t.Fatal("before DROP TABLE, the table has no index entry")
	}
	batch(t, l, step("DROP TABLE docs"))
	if left := keysIn(t, lastState(t, e), span.Start, span.End); len(left) != 0 {
		t.Errorf("after DROP TABLE, the index entries are %x, want none", left)
	}
}

// The definitions with indexes and the index entries are a part of the
// state: a restart from the checkpoint and a replay of the entries from the
// empty state build the same state, with the same digest, and with the
// entries of the rows.
func TestTheIndexesSurviveACheckpointAndAReplay(t *testing.T) {
	fsys := vfs.NewMem()
	e := openLife(t, fsys)
	l := e.start(t, &fixedClock{t0})
	batch(t, l, createDocsDDL...)
	seedDocs(t, l)
	t1, err := tenant.Parse("t1", "the tenant of the test")
	if err != nil {
		t.Fatal(err)
	}
	t2, err := tenant.Parse("t2", "the tenant of the test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.ExecuteTx(t.Context(), t1, []Step{step("UPDATE docs SET tags = ARRAY['q'] WHERE id = 1")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ExecuteTx(t.Context(), t2, []Step{step("DELETE FROM docs WHERE id = 4")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	want, err := e.machine.Digest()
	if err != nil {
		t.Fatal(err)
	}
	entries := slices.Clone(e.log.entries)
	e.stop(t)

	restarted := openMachine(t, fsys)
	if got, err := restarted.Digest(); err != nil || got != want {
		t.Errorf("the digest of the state after a restart from the checkpoint = %v, %v; want %v", got, err, want)
	}
	tables, _ := restarted.Layers()
	checkDocEntries(t, "after a restart", tables)

	replayed, err := statemachine.Open(vfs.NewMem(), stateDir, statemachine.Options{Tables: kv.Options{Clock: clock.Real{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := replayed.Close(); err != nil {
			t.Errorf("close the state machine: %v", err)
		}
	})
	for i, data := range entries {
		if err := replayed.Apply(logentry.LSN(i+1), data); err != nil {
			t.Fatalf("apply the entry at LSN %d: %v", i+1, err)
		}
	}
	if got, err := replayed.Digest(); err != nil || got != want {
		t.Errorf("the digest of the state after a replay from the empty state = %v, %v; want %v", got, err, want)
	}
}
