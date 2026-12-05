package queryprocessor

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// The tables of the tests of the reads by an index: plain has no index,
// and idx has the same columns and rows, with an index of a column that
// allows NULL, an index in descending order, and a multi-valued index.
var createTwinsDDL, createTwinsDML = func() ([]Step, []Step) {
	const columns = " (id INT64, s Nullable(STRING), n INT64, tags Array(STRING), PRIMARY KEY (id))"
	const rows = " (id, s, n, tags) VALUES (1, 'a', 1, ARRAY['x']), (2, 'b', 2, ARRAY['x', 'y']), (3, NULL, 3, ARRAY[]), (4, 'a', 2, ARRAY['y', 'y']), (5, 'c', 1, ARRAY['z', 'x', 'y']), (6, NULL, 2, ARRAY['z'])"
	return []Step{
			step("CREATE TABLE plain" + columns),
			step("CREATE TABLE idx" + columns),
			step("CREATE INDEX by_s ON idx (s)"),
			step("CREATE INDEX by_n ON idx (n DESC, s)"),
			step("CREATE INDEX by_tags ON idx (tags, n)"),
		}, []Step{
			step("INSERT INTO plain" + rows),
			step("INSERT INTO idx" + rows),
		}
}()

// A read by an index returns the rows that the same read of a table without
// the index returns: a condition of equality or of a range on a column that
// allows NULL, IS NULL, a range on a column in descending order, and has,
// has_any, and has_all on the Array of a multi-valued index, which returns
// each row once. EXPLAIN shows that each read of the table with the indexes
// reads by an index.
func TestAReadByAnIndexReturnsTheRowsOfAReadWithoutIt(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, createTwinsDDL...)
	batch(t, l, createTwinsDML...)
	for _, where := range []string{
		"s = 'a'",
		"s IS NULL",
		"s IN ('a', 'c', NULL)",
		"s = NULL",
		"s > 'a'",
		"s >= 'a' AND s < 'c'",
		"'b' >= s",
		"n = 2",
		"n > 1",
		"n <= 2",
		"n BETWEEN 2 AND 3",
		"n = 2 AND s IS NULL",
		"n = 2 AND s > 'a'",
		"n IN (1, 3) AND s >= 'b'",
		"has(tags, 'x')",
		"has(tags, 'w')",
		"has_any(tags, ARRAY['x', 'y'])",
		"has_any(ARRAY['z', 'y'], tags)",
		"has_any(tags, CAST(ARRAY[] AS Array(STRING)))",
		"has_all(tags, ARRAY['y', 'x'])",
		"has_all(tags, CAST(ARRAY[] AS Array(STRING)))",
		"has(tags, 'y') AND n >= 2",
		"has_any(tags, ARRAY['x', 'z']) AND n = 1",
	} {
		want := query(t, l, "SELECT id FROM plain WHERE "+where+" ORDER BY id")
		got := query(t, l, "SELECT id FROM idx WHERE "+where+" ORDER BY id")
		if !reflect.DeepEqual(got.Rows, want.Rows) {
			t.Errorf("the rows of idx WHERE %s = %v, want the rows of plain %v", where, got.Rows, want.Rows)
		}
		explained := query(t, l, "EXPLAIN SELECT id FROM idx WHERE "+where)
		if len(explained.Rows) != 1 || !types.Equal(explained.Rows[0][3], str("INDEX")) {
			t.Errorf("EXPLAIN of the read of idx WHERE %s = %v, want a read by an index", where, explained.Rows)
		}
	}
}

// A read by an index gives its rows in the order of the index, and then of
// the primary key, so a query in that order needs no sort: it returns the
// rows of the same query on the table without the index, in the same
// order. A column with one value in the ranges orders no row, a column in
// descending order has NULL first, and a column in ascending order has NULL
// last. A correlated subquery reads so for each row around it.
func TestAReadByAnIndexInTheOrderOfOrderByReturnsTheRowsInThatOrder(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, createTwinsDDL...)
	batch(t, l, createTwinsDML...)
	for _, q := range []string{
		"SELECT id FROM %s WHERE n > 1 ORDER BY n DESC, s, id",
		"SELECT id FROM %s WHERE n = 2 ORDER BY s, id",
		"SELECT id FROM %s WHERE n = 2 ORDER BY s NULLS FIRST, id",
		"SELECT id FROM %s WHERE n = 2 ORDER BY s DESC, id",
		"SELECT id FROM %s WHERE n = 2 AND s > 'a' ORDER BY s",
		"SELECT id FROM %s WHERE s > 'a' ORDER BY s, id",
		"SELECT id FROM %s WHERE s IS NULL ORDER BY id",
		"SELECT id FROM %s WHERE s IS NULL ORDER BY s, id DESC",
		"SELECT t.id, ARRAY(SELECT u.id FROM %[1]s AS u WHERE u.n = t.n ORDER BY u.s, u.id) AS same FROM %[1]s AS t ORDER BY t.id",
	} {
		want := query(t, l, fmt.Sprintf(q, "plain"))
		got := query(t, l, fmt.Sprintf(q, "idx"))
		if len(want.Rows) == 0 || !reflect.DeepEqual(got.Rows, want.Rows) {
			t.Errorf("the rows of %s = %v, want the rows of plain %v", fmt.Sprintf(q, "idx"), got.Rows, want.Rows)
		}
	}
}

// A read by an index records the range of the entries that it reads, as a
// read of the entries of its table, and the key of each row that it reads
// through an entry.
func TestAReadByAnIndexRecordsItsEntriesAndItsRows(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l, createTwinsDDL...)
	batch(t, l, createTwinsDML...)
	tab := tableOf(t, l, "idx")
	tx := begin(t, l)
	runIn(t, tx, step("SELECT id FROM idx WHERE s = 'b'"))
	entries, err := keyspace.IndexEntryValuesSpan(uint64(tab.ID), 1, keyspace.NoTenant(), []keyspace.EntryValue{keyspace.EntryOf(keyspace.String("b"), false)})
	if err != nil {
		t.Fatal(err)
	}
	row := rowKey(t, tab, 2)
	got := tx.Reads()
	if len(got) != 2 ||
		got[0].Kind != keys.IndexEntry || got[0].Object != uint64(tab.ID) || !bytes.Equal(got[0].Lower, entries.Start) || !bytes.Equal(got[0].Upper, entries.End) ||
		got[1].Kind != keys.TableRow || got[1].Object != uint64(tab.ID) || !bytes.Equal(got[1].Lower, row) || !bytes.Equal(got[1].Upper, append(bytes.Clone(row), 0)) {
		t.Errorf("the reads of the read by the index = %+v, want the entries %x to %x of the table %d, and then the row %x", got, entries.Start, entries.End, tab.ID, row)
	}
}

// A transaction A that reads by an index conflicts with a transaction B
// that committed after the snapshot of A when B wrote into the ranges that A
// read: an entry in the range of the entries of A, which a row that comes
// into the range or leaves it writes, or a row that A read through an
// entry. A write of a row out of the ranges does not conflict, also when it
// changes the entries of another index of the table, while a read of the
// whole table by its primary key conflicts with it.
func TestAReadByAnIndexConflictsOnlyWithAWriteIntoItsRanges(t *testing.T) {
	const (
		byS    = "SELECT id FROM d WHERE s = 'a'"
		byTags = "SELECT id FROM d WHERE has(tags, 'x')"
	)
	for _, c := range []struct {
		name     string
		a, b     string
		conflict bool
	}{
		{"an insert of a row out of the range", byS, "INSERT INTO d (id, s, v, tags) VALUES (4, 'b', 0, ARRAY['x'])", false},
		{"an insert of a row in the range", byS, "INSERT INTO d (id, s, v, tags) VALUES (4, 'a', 0, ARRAY[])", true},
		{"a change of a row out of the range", byS, "UPDATE d SET v = 1 WHERE id = 2", false},
		{"a change of a row out of the range, read by the primary key", "SELECT id FROM d WHERE v = 0", "UPDATE d SET v = 1 WHERE id = 2", true},
		{"a change of a row that the read read", byS, "UPDATE d SET v = 1 WHERE id = 1", true},
		{"a row that comes into the range", byS, "UPDATE d SET s = 'a' WHERE id = 2", true},
		{"a row that leaves the range", byS, "UPDATE d SET s = 'c' WHERE id = 1", true},
		{"a row that moves out of the range", byS, "UPDATE d SET s = 'c' WHERE id = 2", false},
		{"a change of the entries of another index", byS, "UPDATE d SET tags = ARRAY['x'] WHERE id = 2", false},
		{"a delete of a row out of the range", byS, "DELETE FROM d WHERE id = 2", false},
		{"IS NULL, and an insert of NULL", "SELECT id FROM d WHERE s IS NULL", "INSERT INTO d (id, s, v, tags) VALUES (4, NULL, 0, ARRAY[])", true},
		{"IS NULL, and an insert of a value", "SELECT id FROM d WHERE s IS NULL", "INSERT INTO d (id, s, v, tags) VALUES (4, 'z', 0, ARRAY[])", false},
		{"IN with NULL, and an insert of NULL", "SELECT id FROM d WHERE s IN ('q', NULL)", "INSERT INTO d (id, s, v, tags) VALUES (4, NULL, 0, ARRAY[])", false},
		{"a range, and an insert before it", "SELECT id FROM d WHERE s > 'a'", "INSERT INTO d (id, s, v, tags) VALUES (4, 'a', 0, ARRAY[])", false},
		{"a range, and an insert in it", "SELECT id FROM d WHERE s > 'a'", "INSERT INTO d (id, s, v, tags) VALUES (4, 'c', 0, ARRAY[])", true},
		{"a range, and an insert of NULL", "SELECT id FROM d WHERE s > 'a'", "INSERT INTO d (id, s, v, tags) VALUES (4, NULL, 0, ARRAY[])", false},
		{"has, and an insert without the element", byTags, "INSERT INTO d (id, s, v, tags) VALUES (4, 'a', 0, ARRAY['y'])", false},
		{"has, and an insert with the element", byTags, "INSERT INTO d (id, s, v, tags) VALUES (4, 'b', 0, ARRAY['y', 'x'])", true},
		{"has, and a row that gets the element", byTags, "UPDATE d SET tags = ARRAY['y', 'x'] WHERE id = 2", true},
		{"has, and a change of a row without the element", byTags, "UPDATE d SET v = 1 WHERE id = 2", false},
		{"an update by an index, and an insert out of its range", "UPDATE d SET v = 5 WHERE s = 'a'", "INSERT INTO d (id, s, v, tags) VALUES (4, 'b', 0, ARRAY[])", false},
		{"a delete by an index, and an insert in its range", "DELETE FROM d WHERE s = 'a'", "INSERT INTO d (id, s, v, tags) VALUES (4, 'a', 0, ARRAY[])", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newEnv(t, true).start(t, &fixedClock{t0})
			batch(t, l,
				step("CREATE TABLE d (id INT64, s Nullable(STRING), v INT64, tags Array(STRING), PRIMARY KEY (id))"),
				step("CREATE INDEX by_s ON d (s)"),
				step("CREATE INDEX by_tags ON d (tags)"),
				step("CREATE TABLE u (id INT64, PRIMARY KEY (id))"),
			)
			batch(t, l, step("INSERT INTO d (id, s, v, tags) VALUES (1, 'a', 0, ARRAY['x']), (2, 'b', 0, ARRAY['y']), (3, NULL, 0, ARRAY[])"))
			a := begin(t, l)
			steps := []Step{step(c.a)}
			if strings.HasPrefix(c.a, "SELECT") {
				// A writes, so that its commit checks its reads.
				steps = append(steps, step("INSERT INTO u (id) VALUES (1)"))
			}
			runIn(t, a, steps...)
			batch(t, l, step(c.b))
			err := l.commit(t.Context(), a, l.adj.Commit)
			switch {
			case c.conflict && !errors.Is(err, errConflict):
				t.Errorf("the commit of A (%s) after B (%s) = %v, want a conflict", c.a, c.b, err)
			case !c.conflict && err != nil:
				t.Errorf("the commit of A (%s) after B (%s) = %v, want nil", c.a, c.b, err)
			}
		})
	}
}

// A transaction with a tenant ID reads a table with a tenant column by an
// index, and reads the rows of its tenant alone. A transaction without a
// tenant ID reads the rows of every tenant, by the primary key. Its values
// of the primary key name the rows of their tenants, and are the keys of
// the rows.
func TestAReadByAnIndexOfATenantReadsTheRowsOfTheTenant(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l,
		step("CREATE TABLE docs (id INT64, s STRING, tn STRING, PRIMARY KEY (id)) TENANT BY tn"),
		step("CREATE INDEX by_s ON docs (s)"),
	)
	x, err := tenant.Parse("x", "the tenant of the test")
	if err != nil {
		t.Fatal(err)
	}
	y, err := tenant.Parse("y", "the tenant of the test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.ExecuteTx(t.Context(), x, []Step{step("INSERT INTO docs (id, s) VALUES (1, 'a'), (3, 'b'), (4, 'a')")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ExecuteTx(t.Context(), y, []Step{step("INSERT INTO docs (id, s) VALUES (2, 'a')")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	const sql = "SELECT id FROM docs WHERE s = 'a' ORDER BY id"
	res, err := l.ExecuteTx(t.Context(), x, []Step{step(sql), step("EXPLAIN " + sql)}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]types.Value{row(i64(1)), row(i64(4))}; !reflect.DeepEqual(res[0].Rows, want) {
		t.Errorf("the rows of the tenant x with s = 'a' = %v, want %v", res[0].Rows, want)
	}
	if got := res[1].Rows; len(got) != 1 || !types.Equal(got[0][3], str("INDEX")) || !types.Equal(got[0][4], str("by_s")) {
		t.Errorf("EXPLAIN in the tenant x = %v, want a read by the index by_s", got)
	}
	everyTenant := query(t, l, sql)
	if want := [][]types.Value{row(i64(1).InTenant("x")), row(i64(2).InTenant("y")), row(i64(4).InTenant("x"))}; !reflect.DeepEqual(everyTenant.Rows, want) {
		t.Errorf("the rows of every tenant with s = 'a' = %v, want %v", everyTenant.Rows, want)
	}
	explainedAll := query(t, l, "EXPLAIN "+sql)
	if got := explainedAll.Rows; len(got) != 1 || !types.Equal(got[0][3], str("PRIMARY KEY")) || got[0][5].Len() != 0 {
		t.Errorf("EXPLAIN without a tenant = %v, want a read of the whole table by the primary key", got)
	}
}

// A batch reads by an index that it created, over the rows that it wrote
// and changed.
func TestABatchReadsByTheIndexThatItCreated(t *testing.T) {
	l := newEnv(t, true).start(t, &fixedClock{t0})
	batch(t, l,
		step("CREATE TABLE d (id INT64, s STRING, PRIMARY KEY (id))"),
		step("CREATE INDEX by_s ON d (s)"),
	)
	res := batch(t, l,
		step("INSERT INTO d (id, s) VALUES (1, 'a'), (2, 'b')"),
		step("INSERT INTO d (id, s) VALUES (3, 'a')"),
		step("UPDATE d SET s = 'a' WHERE id = 2"),
		step("DELETE FROM d WHERE id = 1"),
		step("SELECT id FROM d WHERE s = 'a' ORDER BY id"),
		step("EXPLAIN SELECT id FROM d WHERE s = 'a'"))
	if want := [][]types.Value{row(i64(2)), row(i64(3))}; !reflect.DeepEqual(res[4].Rows, want) {
		t.Errorf("the rows with s = 'a' in the batch = %v, want %v", res[4].Rows, want)
	}
	if got := res[5].Rows; len(got) != 1 || !types.Equal(got[0][4], str("by_s")) {
		t.Errorf("EXPLAIN in the batch = %v, want a read by the index by_s", got)
	}
}
