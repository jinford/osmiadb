package conformance

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The tests in this file run CREATE INDEX in the batch that creates its
// table, with rows before and after it, and check the errors of the
// definitions of indexes, of the tables that a transaction did not create,
// and of the size of the entries.

// The indexed table of the tests of this file.
const createIndexedDocs = "CREATE TABLE docs (id INT64, s Nullable(STRING), tags Array(STRING), PRIMARY KEY (id))"

var indexedDocsColumns = []*osmiav1.Column{{Name: "id", Type: "INT64"}, {Name: "s", Type: "Nullable(STRING)"}, {Name: "tags", Type: "Array(STRING)"}}

// doc returns a row of the table docs. A nil s is NULL.
func indexedDoc(id int64, s *string, tags ...string) *osmiav1.Row {
	sv := nullValue()
	if s != nil {
		sv = stringValue(*s)
	}
	elems := make([]*osmiav1.Value, len(tags))
	for i, tag := range tags {
		elems[i] = stringValue(tag)
	}
	return values(int64Value(id), sv, arrayValue(elems...))
}

// strPtr returns a pointer to s.
func strPtr(s string) *string { return &s }

// CREATE INDEX in the batch that creates its table succeeds, among rows that
// the batch writes before and after it, and returns no count and no rows.
// CREATE INDEX IF NOT EXISTS of the name of an index of the table does
// nothing, also with another definition, and also in a later batch, where
// the table is not one that the batch created. The rows stay as the
// statements wrote them, in later batches and after a restart.
func TestCreateIndexIndexesTheTableOfItsBatch(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			res := cl.execDDL(t,
				sqlStep(createIndexedDocs),
				sqlStep("CREATE INDEX by_s ON docs (s DESC, id)"),
				sqlStep("CREATE INDEX IF NOT EXISTS by_s ON docs (tags)"),
				sqlStep("CREATE INDEX by_tags ON docs (tags ASC)"),
			)
			for i, r := range res {
				if r.GetCount() != 0 || r.GetRows() != nil {
					t.Errorf("the result of the CREATE INDEX/TABLE %d is %v, want the count 0 and no rows", i, r)
				}
			}
			dml := cl.batch(t,
				sqlStep("INSERT INTO docs (id, s, tags) VALUES (1, 'a', ARRAY['x', 'y', 'x']), (2, NULL, ARRAY[])"),
				sqlStep("INSERT INTO docs (id, s, tags) VALUES (3, 'b', ARRAY['z'])"),
				sqlStep("SELECT * FROM docs"),
			)
			checkResult(t, "SELECT after CREATE INDEX", dml[2], indexedDocsColumns, []*osmiav1.Row{indexedDoc(1, strPtr("a"), "x", "y", "x"), indexedDoc(2, nil), indexedDoc(3, strPtr("b"), "z")}, false)
			cl.execDDL(t, sqlStep("CREATE INDEX IF NOT EXISTS by_tags ON docs (s)"))
			cl.batch(t,
				sqlStep("UPDATE docs SET s = 'c', tags = ARRAY['w'] WHERE id = 1"),
				sqlStep("DELETE FROM docs WHERE id = 2"),
			)
			want := []*osmiav1.Row{indexedDoc(1, strPtr("c"), "w"), indexedDoc(3, strPtr("b"), "z")}
			cl.checkBoth(t, "SELECT * FROM docs", nil, indexedDocsColumns, want, false)
			if c.configuration == configSingleNode {
				s = s.restart(t)
				newClient(t, s, c.entryPoint).checkBoth(t, "SELECT * FROM docs", nil, indexedDocsColumns, want, false)
			}
		},
	})
}

// CREATE INDEX checks the definition of the index: its name, which no
// other index of the table has, and its columns, each a column of the table
// at most once, of a type that an index takes, with at most one Array. On a
// table that the transaction did not create, it fails with UNIMPLEMENTED,
// with or without IN BACKGROUND. On a table that the transaction created,
// IN BACKGROUND fails with INVALID_REQUEST. A failed batch leaves no table.
func TestCreateIndexChecksItsDefinition(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t, sqlStep(createIndexedDocs), sqlStep("CREATE INDEX by_s ON docs (s)"))

			invalid := failure{code: connect.CodeInvalidArgument, reason: "INVALID_REQUEST"}
			unimplemented := failure{code: connect.CodeUnimplemented}
			const createAll = "CREATE TABLE every (id INT64, j JSON, st Struct(a INT64), m Map(STRING, INT64), sa Array(Struct(a INT64)), a1 Array(INT64), a2 Array(STRING), n Nullable(DECIMAL(12, 2)), PRIMARY KEY (id))"
			for _, tc := range []struct {
				// before is the statements of the batch between CREATE
				// TABLE every and sql.
				before []string
				sql    string
				want   failure
			}{
				{[]string{"CREATE INDEX by_s ON every (id)"}, "CREATE INDEX by_s ON every (n)", failure{code: connect.CodeAlreadyExists, reason: "OBJECT_ALREADY_EXISTS", metadata: map[string]string{"objectType": "index", "objectName": "every.by_s"}}},
				{nil, "CREATE INDEX by_j ON every (j)", invalid},
				{nil, "CREATE INDEX by_st ON every (st)", invalid},
				{nil, "CREATE INDEX by_m ON every (m)", invalid},
				{nil, "CREATE INDEX by_sa ON every (sa)", invalid},
				{nil, "CREATE INDEX by_arrays ON every (a1, n, a2)", invalid},
				{nil, "CREATE INDEX by_twice ON every (n, id, n)", invalid},
				{nil, "CREATE INDEX by_nope ON every (nope)", failure{code: connect.CodeNotFound, reason: "OBJECT_NOT_FOUND", metadata: map[string]string{"objectType": "column", "objectName": "every.nope"}}},
				{nil, "CREATE INDEX By_upper ON every (n)", failure{code: connect.CodeInvalidArgument, reason: "INVALID_VALUE"}},
				{nil, "CREATE INDEX by_n ON every (n DESC) IN BACKGROUND", invalid},
			} {
				cl.execDDLFails(t, tc.want, sqlSteps(append(append([]string{createAll}, tc.before...), tc.sql)...)...)
			}
			got, _ := cl.query(t, &osmiav1.QueryRequest{Sql: "SELECT * FROM every"})
			checkFailure(t, "Query of a table that the failed batches created", got, missingTable("every"))
			cl.execDDL(t, sqlStep(createAll), sqlStep("CREATE INDEX by_all ON every (a1 DESC, n, id)"))

			for _, sql := range []string{
				"CREATE INDEX by_tags ON docs (tags)",
				"CREATE INDEX by_tags ON docs (tags) IN BACKGROUND",
			} {
				cl.execDDLFails(t, unimplemented, sqlStep(sql))
			}
			cl.execDDLFails(t, missingTable("nope"), sqlStep("CREATE INDEX by_a ON nope (a)"))
			cl.execDDLFails(t, failure{code: connect.CodeAlreadyExists, reason: "OBJECT_ALREADY_EXISTS", metadata: map[string]string{"objectType": "index", "objectName": "docs.by_s"}}, sqlStep("CREATE INDEX by_s ON docs (tags)"))
		},
	})
}

// entryString returns a value of the column s of a row of the table tbl,
// which has one index of s, such that the key of the entry of the row with
// the ID 1 has exactly size bytes.
func entryString(t *testing.T, tbl *catalog.Table, size int) string {
	t.Helper()
	for n := size; n > 0; n-- {
		v := strings.Repeat("k", n)
		keys, err := access.Table{Def: tbl}.EntryKeys([]types.Value{types.Int64Value(1), types.StringValue(v)})
		if err != nil {
			t.Fatal(err)
		}
		if len(keys[0]) == size {
			return v
		}
		if len(keys[0]) < size {
			break
		}
	}
	t.Fatalf("no value gives the entry of the table %d exactly %d bytes", tbl.ID, size)
	return ""
}

// A row whose index entry has exactly 4 KiB in its key is written by INSERT
// and by UPDATE. A key one byte larger fails with INVALID_VALUE, from
// INSERT, from UPDATE, and from CREATE INDEX of the rows of its batch. The
// failed batches write nothing.
func TestAnIndexEntryOverTheLimitOfAKeyFails(t *testing.T) {
	parallel(t)
	// The first table of a new server gets the object ID after the
	// namespace public. The IDs of the first tables have one size in a key.
	tbl := catalog.NewTable(catalog.PublicID + 1)
	for _, c := range []struct {
		name string
		kind types.Kind
	}{{"id", types.Int64}, {"s", types.String}} {
		if _, err := tbl.AddColumn(c.name, types.Of(c.kind)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := tbl.AddIndex("by_s", []catalog.IndexColumn{{ID: 2}}); err != nil {
		t.Fatal(err)
	}
	at := entryString(t, tbl, keyMaxBytes)
	over := entryString(t, tbl, keyMaxBytes+1)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t,
				sqlStep("CREATE TABLE strs (id INT64, s STRING, PRIMARY KEY (id))"),
				sqlStep("CREATE INDEX by_s ON strs (s)"),
				sqlStep("CREATE TABLE late (id INT64, s STRING, PRIMARY KEY (id))"),
				sqlStep("CREATE INDEX by_s ON late (s)"),
			)
			cl.batch(t, sqlStep("INSERT INTO strs (id, s) VALUES (1, ?)", stringValue(at)))
			cl.batch(t, sqlStep("INSERT INTO strs (id, s) VALUES (2, 'b')"), sqlStep("UPDATE strs SET s = ? WHERE id = 2", stringValue(at[1:]+"c")))
			invalid := failure{code: connect.CodeInvalidArgument, reason: "INVALID_VALUE"}
			cl.fails(t, invalid, sqlStep("INSERT INTO strs (id, s) VALUES (4, ?)", stringValue(over)))
			cl.fails(t, invalid, sqlStep("INSERT INTO strs (id, s) VALUES (3, 'z')"), sqlStep("UPDATE strs SET s = ? WHERE id = 1", stringValue(over)))
			cl.fails(t, invalid, sqlStep("INSERT INTO late (id, s) VALUES (1, ?)", stringValue(over)))
			if r := cl.batch(t, sqlStep("SELECT id FROM strs"))[0]; r.GetCount() != 2 {
				t.Errorf("SELECT after the failed batches has the count %d, want 2", r.GetCount())
			}
			if r := cl.batch(t, sqlStep("SELECT id FROM late"))[0]; r.GetCount() != 0 {
				t.Errorf("SELECT of late after failed INSERT has the count %d, want 0", r.GetCount())
			}
		},
	})
}

// wideRow is a row of the table wide that names its primary key id, and
// the value 5 for its column c0 when five is true, and NULL otherwise.
type wideRow struct {
	id   string
	five bool
}

// indexedWideBytes returns the bytes that an INSERT of the row r into the
// table tab writes: the key and the value of the row, and the key of the
// entry of the index of tab.
func indexedWideBytes(t *testing.T, tab *catalog.Table, r wideRow) int {
	t.Helper()
	row := make([]types.Value, len(tab.Columns))
	row[0] = types.StringValue(r.id)
	for i := 1; i < len(row); i++ {
		row[i] = types.Null()
	}
	if r.five {
		row[1] = types.Int64Value(5)
	}
	tbl := access.Table{Def: tab}
	k, v, err := tbl.EncodeRow(row)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := tbl.EntryKeys(row)
	if err != nil {
		t.Fatal(err)
	}
	return len(k) + len(v) + len(entries[0])
}

// indexedWideRows returns rows of wide whose writes add up to n bytes, with
// the primary keys that begin with prefix. Each byte of a primary key adds
// three bytes: one to the key of the row, and two to the key of its entry,
// which holds the primary key twice. A row with the value 5 in c0 has one
// byte more. The last two rows fill the rest.
func indexedWideRows(t *testing.T, tab *catalog.Table, prefix string, n int) []wideRow {
	t.Helper()
	full := indexedWideBytes(t, tab, wideRow{id: prefix + "0000000"})
	count := n/full - 2
	rows := make([]wideRow, count, count+2)
	for i := range count {
		rows[i] = wideRow{id: fmt.Sprintf("%s%07d", prefix, i)}
	}
	rest := n - count*full
	for _, fives := range [][2]bool{{false, false}, {true, false}, {true, true}} {
		a := wideRow{id: prefix + "y", five: fives[0]}
		b := wideRow{id: prefix + "x", five: fives[1]}
		d := rest - indexedWideBytes(t, tab, a) - indexedWideBytes(t, tab, b)
		if d < 0 || d%3 != 0 {
			continue
		}
		b.id += strings.Repeat("z", d/3)
		rows = append(rows, a, b)
		total := 0
		for _, r := range rows {
			total += indexedWideBytes(t, tab, r)
		}
		if total != n {
			t.Fatalf("the rows write %d bytes, want %d", total, n)
		}
		return rows
	}
	t.Fatalf("no two rows fill the %d bytes after %d rows", rest, count)
	return nil
}

// insertIndexedWide returns the INSERT of the rows of wide.
func insertIndexedWide(rows []wideRow) string {
	var sql strings.Builder
	sql.WriteString("INSERT INTO wide (id, c0) VALUES ")
	for i, r := range rows {
		if i > 0 {
			sql.WriteString(", ")
		}
		c0 := "NULL"
		if r.five {
			c0 = "5"
		}
		fmt.Fprintf(&sql, "('%s', %s)", r.id, c0)
	}
	return sql.String()
}

// The writes of the index entries count in the limit of the writes of a
// transaction. A batch whose rows and index entries have exactly 64 MiB
// commits, and a batch with one byte more fails with TX_TOO_LARGE and
// limit=writes, while its rows alone are well under the limit.
func TestTheWritesOfIndexesCountInTheLimitOfATransaction(t *testing.T) {
	parallel(t)
	tab := stringKeyTable(t, wideNullColumns)
	if _, err := tab.AddIndex("by_id", []catalog.IndexColumn{{ID: 1}}); err != nil {
		t.Fatal(err)
	}
	runScenario(t, scenario{
		// The count of the writes does not depend on the entry point.
		entryPoints:    []entryPoint{entryGRPC},
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          batchOnly("the batch at the limit holds the rows of one statement, which an interactive transaction counts the same way"),
		large:          true,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch(createWide(), "CREATE INDEX by_id ON wide (id)")); got.code != 0 {
				t.Fatalf("CREATE TABLE wide and CREATE INDEX = %v, want their results", got)
			}
			for over, prefix := range []string{"0", "1"} {
				rows := indexedWideRows(t, tab, prefix, maxTxWriteBytes+over)
				got, res := cl.executeTxResponse(t, sqlBatch(insertIndexedWide(rows)))
				if over == 0 {
					if got.code != 0 || res.GetResults()[0].GetCount() != uint64(len(rows)) {
						t.Fatalf("a batch whose writes have %d bytes with its index entries = %v, want the count %d", maxTxWriteBytes, got, len(rows))
					}
					continue
				}
				if got.code != connect.CodeResourceExhausted || got.reason != "TX_TOO_LARGE" || !maps.Equal(got.metadata, map[string]string{"stepIndex": "0", "limit": "writes"}) {
					t.Fatalf("a batch whose writes have %d bytes with its index entries = %v, want RESOURCE_EXHAUSTED with TX_TOO_LARGE and limit=writes", maxTxWriteBytes+1, got)
				}
			}
		},
	})
}

// A table has at most 64 indexes and unique constraints together: the 64th
// CREATE INDEX succeeds, and the 65th fails with INVALID_VALUE.
func TestATableHasAtMost64Indexes(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			sqls := []string{"CREATE TABLE many (id INT64, n INT64, PRIMARY KEY (id))"}
			for i := range 64 {
				sqls = append(sqls, fmt.Sprintf("CREATE INDEX i%d ON many (n, id)", i))
			}
			cl.execDDLFails(t, failure{code: connect.CodeInvalidArgument, reason: "INVALID_VALUE"}, sqlSteps(append(sqls, "CREATE INDEX i64 ON many (id)")...)...)
			cl.execDDL(t, sqlSteps(sqls...)...)
			cl.batch(t, sqlStep("INSERT INTO many (id, n) VALUES (1, 2)"))
			cl.checkBoth(t, "SELECT * FROM many", nil, []*osmiav1.Column{{Name: "id", Type: "INT64"}, {Name: "n", Type: "INT64"}}, []*osmiav1.Row{values(int64Value(1), int64Value(2))}, false)
		},
	})
}
