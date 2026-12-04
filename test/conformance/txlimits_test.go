package conformance

import (
	"fmt"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"maps"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/typestest"
)

// The limits of the size of a transaction count the bytes of the keys and
// the values as the server encodes them. The tests compute those sizes with
// the encoding of the rows of the server, for a definition like the one of
// the table that they create. The key of a row begins with the ID of its
// table, and that ID has the same size for each of the first tables of a
// server.

// The limits of the size of a transaction.
const (
	// maxTxWriteBytes is the limit of the writes: the bytes of the key and
	// of the value of each write.
	maxTxWriteBytes = 64 << 20
	// maxTxReadBytes is the limit of the record of the reads: the bytes of
	// the key of each read of one key, and of the two keys at the ends of
	// each range.
	maxTxReadBytes = 4 << 20
	// maxKeyBytes is the limit of the key of a row: the bytes of its
	// encoded key.
	maxKeyBytes = 4 << 10
)

// wideNullColumns is the number of the Nullable columns of the table wide.
// A row with NULL in each of them has a value of some KiB, while the INSERT
// names only its primary key. So a batch of a few hundred KiB writes the
// limit of the writes. With the primary key, the table has the 1,000 columns
// that a table can have at most.
const wideNullColumns = 999

// createWide returns the statement that creates the table wide: a STRING
// primary key, and wideNullColumns Nullable INT64 columns.
func createWide() string {
	var b strings.Builder
	b.WriteString("CREATE TABLE wide (id STRING")
	for i := range wideNullColumns {
		fmt.Fprintf(&b, ", c%d Nullable(INT64)", i)
	}
	b.WriteString(", PRIMARY KEY (id))")
	return b.String()
}

// stringKeyTable returns a definition like the one of a table that
// createWide or "CREATE TABLE <name> (id STRING, PRIMARY KEY (id))" makes:
// a STRING primary key, and nulls Nullable INT64 columns.
func stringKeyTable(t *testing.T, nulls int) *catalog.Table {
	t.Helper()
	tab := catalog.NewTable(catalog.PublicID + 1)
	id, err := tab.AddColumn("id", types.Of(types.String))
	if err != nil {
		t.Fatal(err)
	}
	for i := range nulls {
		if _, err := tab.AddColumn(fmt.Sprintf("c%d", i), typestest.Nullable(types.Of(types.Int64))); err != nil {
			t.Fatal(err)
		}
	}
	if err := tab.SetPrimaryKey("_pkey", []catalog.ColumnID{id}); err != nil {
		t.Fatal(err)
	}
	return tab
}

// rowBytes returns the size of the key of the row of tab with the primary
// key id and NULL in each other column, and the size of its key and its
// value together.
func rowBytes(t *testing.T, tab *catalog.Table, id string) (key, all int) {
	t.Helper()
	row := make([]types.Value, len(tab.Columns))
	row[0] = types.StringValue(id)
	for i := 1; i < len(row); i++ {
		row[i] = types.Null()
	}
	k, v, err := access.Table{Def: tab}.EncodeRow(row)
	if err != nil {
		t.Fatal(err)
	}
	return len(k), len(k) + len(v)
}

// idsOfSize returns primary keys that begin with prefix, whose sizes add up
// to n bytes. size gives the size of the primary key id, and grows by one
// byte for each byte of id. Each key but the last has the prefix and 7
// digits. The last fills the rest with the letter z.
func idsOfSize(t *testing.T, prefix string, n int, size func(id string) int) []string {
	t.Helper()
	base := size("")
	full := size(prefix + "0000000")
	count := (n - base - len(prefix) - 1) / full
	ids := make([]string, count+1)
	for i := range count {
		ids[i] = fmt.Sprintf("%s%07d", prefix, i)
	}
	ids[count] = prefix + strings.Repeat("z", n-count*full-base-len(prefix))
	total := 0
	for _, id := range ids {
		total += size(id)
	}
	if total != n {
		t.Fatalf("the keys add up to %d bytes, want %d", total, n)
	}
	return ids
}

// A batch whose writes have exactly 64 MiB commits. A batch whose writes
// have one byte more fails with TX_TOO_LARGE and limit=writes. Each write of
// a row counts the bytes of its key and of its value, and each delete of a
// row counts the bytes of its key. Each batch deletes rows of some KiB, and
// inserts rows up to its size. The rows that TRUNCATE TABLE removes count
// nothing: a batch that removes more than 64 MiB of rows with it, and then
// writes exactly 64 MiB, commits.
func TestTheWritesOfATransactionHaveALimit(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		large:          true,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch(createWide())); got.code != 0 {
				t.Fatalf("CREATE TABLE wide = %v, want its result", got)
			}
			tab := stringKeyTable(t, wideNullColumns)
			// The rows that each batch deletes: those of d for the batch at
			// the limit, and those of e for the one over it.
			const deletes = 100
			doomed := map[string][]string{}
			for _, p := range []string{"d", "e"} {
				for i := range deletes {
					doomed[p] = append(doomed[p], fmt.Sprintf("%s%02d", p, i))
				}
			}
			if got := cl.executeTx(t, sqlBatch(insertWide(append(slices.Clone(doomed["d"]), doomed["e"]...)))); got.code != 0 {
				t.Fatalf("the INSERT of the rows to delete = %v, want its result", got)
			}
			for over, p := range []string{"d", "e"} {
				deleted := 0
				for _, id := range doomed[p] {
					key, _ := rowBytes(t, tab, id)
					deleted += key
				}
				ids := idsOfSize(t, fmt.Sprint(over), maxTxWriteBytes+over-deleted, func(id string) int {
					_, all := rowBytes(t, tab, id)
					return all
				})
				got, res := cl.executeTxResponse(t, sqlBatch(
					fmt.Sprintf("DELETE FROM wide WHERE id >= '%s' AND id < '%s'", p, p+"~"),
					insertWide(ids),
				))
				if over == 0 {
					if got.code != 0 || res.GetResults()[0].GetCount() != deletes || res.GetResults()[1].GetCount() != uint64(len(ids)) {
						t.Fatalf("a batch whose writes have %d bytes = %v, want the counts %d and %d", maxTxWriteBytes, got, deletes, len(ids))
					}
					continue
				}
				if got.code != connect.CodeResourceExhausted || got.reason != "TX_TOO_LARGE" || !maps.Equal(got.metadata, map[string]string{"stepIndex": "1", "limit": "writes"}) {
					t.Fatalf("a batch whose writes have %d bytes = %v, want RESOURCE_EXHAUSTED with TX_TOO_LARGE and limit=writes at the step 1", maxTxWriteBytes+1, got)
				}
			}
			// The table holds the rows of the batch at the limit, 64 MiB, and
			// the rows of e. The count of the writes does not depend on where
			// the server keeps its data, so one configuration checks it.
			if c.configuration != configInMemory {
				return
			}
			ids := idsOfSize(t, "2", maxTxWriteBytes, func(id string) int {
				_, all := rowBytes(t, tab, id)
				return all
			})
			got, res := cl.executeTxResponse(t, sqlBatch("TRUNCATE TABLE wide", insertWide(ids)))
			if got.code != 0 || res.GetResults()[1].GetCount() != uint64(len(ids)) {
				t.Fatalf("a batch that truncates the table, and writes %d bytes, = %v, want the count %d", maxTxWriteBytes, got, len(ids))
			}
		},
	})
}

// insertWide returns the INSERT of the rows of wide with the primary keys
// ids, and NULL in each other column.
func insertWide(ids []string) string {
	var sql strings.Builder
	sql.WriteString("INSERT INTO wide (id) VALUES ")
	for i, id := range ids {
		if i > 0 {
			sql.WriteString(", ")
		}
		fmt.Fprintf(&sql, "('%s')", id)
	}
	return sql.String()
}

// A batch whose record of the reads has exactly 4 MiB commits. A batch
// whose record has one byte more fails with TX_TOO_LARGE and
// limit=read_record. The record counts
// the two keys at the ends of the range that a SELECT scans, and the key
// that each row of an INSERT reads as absent. The reads of keys next to
// each other stay reads of one key each, and do not become one range.
func TestTheRecordOfTheReadsOfATransactionHasALimit(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, sqlBatch("CREATE TABLE empty (id INT64, PRIMARY KEY (id))", "CREATE TABLE keys (id STRING, PRIMARY KEY (id))")); got.code != 0 {
				t.Fatalf("CREATE TABLE = %v, want its results", got)
			}
			span := access.RowSpan(catalog.PublicID + 1)
			scan := len(span.Start) + len(span.End)
			tab := stringKeyTable(t, 0)
			// Each key has about 2 KiB, so that the request stays far below
			// its limit. The last key fills the rest, which is less than two
			// keys, so it stays below the limit of a key.
			const pad = 2000
			for _, over := range []int{0, 1} {
				prefix := fmt.Sprint(over) + strings.Repeat("a", pad)
				ids := idsOfSize(t, prefix, maxTxReadBytes+over-scan, func(id string) int {
					key, _ := rowBytes(t, tab, id)
					return key
				})
				if key, _ := rowBytes(t, tab, ids[len(ids)-1]); key > maxKeyBytes {
					t.Fatalf("the last key has %d bytes, over the limit of %d bytes of a key", key, maxKeyBytes)
				}
				req := sqlBatch("SELECT * FROM empty")
				for _, id := range ids {
					req.Statements = append(req.Statements, &osmiav1.SqlStep{Sql: "INSERT INTO keys (id) VALUES (?)", Params: []*osmiav1.Value{stringValue(id)}})
				}
				got, res := cl.executeTxResponse(t, req)
				if over == 0 {
					if got.code != 0 || len(res.GetResults()) != len(req.GetStatements()) {
						t.Fatalf("a batch whose record of the reads has %d bytes = %v, want a result for each statement", maxTxReadBytes, got)
					}
					continue
				}
				if last := fmt.Sprint(len(req.GetStatements()) - 1); got.code != connect.CodeResourceExhausted || got.reason != "TX_TOO_LARGE" || !maps.Equal(got.metadata, map[string]string{"stepIndex": last, "limit": "read_record"}) {
					t.Fatalf("a batch whose record of the reads has %d bytes = %v, want RESOURCE_EXHAUSTED with TX_TOO_LARGE and limit=read_record at the step %s, the last", maxTxReadBytes+1, got, last)
				}
			}
		},
	})
}
