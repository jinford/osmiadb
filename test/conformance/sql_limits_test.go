package conformance

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"

	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The tests in this file check the limits of the size of a row and of the
// working memory of a statement at their boundary values. Both count the
// encoded bytes that the server computes in one place, so the tests compute
// them with the same encoding.

const (
	// rowMaxBytes is the limit of the size of a row, counted in the bytes
	// of the encoded value of the row.
	rowMaxBytes = 32 << 20
	// statementMemoryMaxBytes is the limit of the working memory of one
	// statement, counted in the bytes of the key and the value of each row
	// that the statement holds to sort the rows.
	statementMemoryMaxBytes = 64 << 20
)

// The table of the tests of this file: the first table of a new server,
// which gets the object ID after the namespace public.
const createBlobs = "CREATE TABLE blobs (id INT64, body STRING, PRIMARY KEY (id))"

// blobsTable returns the definition of the table blobs, as the server
// creates it.
func blobsTable(t *testing.T) *catalog.Table {
	t.Helper()
	tbl := catalog.NewTable(catalog.PublicID + 1)
	id, err := tbl.AddColumn("id", types.Type{Kind: types.Int64})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tbl.AddColumn("body", types.Type{Kind: types.String}); err != nil {
		t.Fatal(err)
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{id}); err != nil {
		t.Fatal(err)
	}
	return tbl
}

// blobBody returns a body of the letter letter for the row id of the table
// blobs, such that the row has size bytes: the bytes of its value, or with
// key true, the bytes of its key and its value.
func blobBody(t *testing.T, tbl *catalog.Table, id int64, letter string, size int, key bool) string {
	t.Helper()
	n := size
	for {
		body := strings.Repeat(letter, n)
		k, v, err := access.Table{Def: tbl}.EncodeRow([]types.Value{types.Int64Value(id), types.StringValue(body)})
		if err != nil {
			t.Fatal(err)
		}
		got := len(v)
		if key {
			got += len(k)
		}
		if got == size {
			return body
		}
		if got < size {
			t.Fatalf("no body gives the row %d exactly %d bytes", id, size)
		}
		n -= got - size
	}
}

// A row whose value has exactly 32 MiB is written by INSERT and by UPDATE.
// A row with one byte more fails with SIZE_LIMIT_EXCEEDED and limit=row, and
// the failed batch writes nothing.
func TestARowOverTheSizeLimitFails(t *testing.T) {
	parallel(t)
	// The combinations share the bodies, which are large.
	at := blobBody(t, blobsTable(t), 1, "a", rowMaxBytes, false)
	over := at + "a"
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.batch(t, sqlStep(createBlobs))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (1, ?)", stringValue(at)))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (2, '')"), sqlStep("UPDATE blobs SET body = ? WHERE id = 2", stringValue(at)))
			t.Logf("covers limit/at 行（全部の列の合計）")

			want := failure{code: connect.CodeResourceExhausted, reason: "SIZE_LIMIT_EXCEEDED", metadata: map[string]string{"limit": "row"}}
			cl.fails(t, want, sqlStep("INSERT INTO blobs VALUES (3, ?)", stringValue(over)))
			cl.fails(t, want, sqlStep("DELETE FROM blobs WHERE id = 2"), sqlStep("UPDATE blobs SET body = ? WHERE id = 1", stringValue(over)))
			r := cl.batch(t, sqlStep("SELECT id FROM blobs"))[0]
			if r.GetCount() != 2 {
				t.Errorf("SELECT after the failed batches has the count %d, want 2", r.GetCount())
			}
			t.Logf("covers limit/over 行（全部の列の合計）")
			t.Logf("covers metadata_value limit=row")
		},
	})
}

// ORDER BY that is not the order of the primary key holds the rows to sort
// them. The rows, with the ids that ExecuteTx keeps for the result, take
// exactly 64 MiB, and sort. One row more fails with SIZE_LIMIT_EXCEEDED and
// limit=statement_memory, in a batch and in a Query. A statement that reads
// the rows in the order of the key, or holds fewer rows, still runs.
func TestASortOverTheWorkingMemoryLimitFails(t *testing.T) {
	parallel(t)
	// The combinations share the bodies, which are large.
	tbl := blobsTable(t)
	first := blobBody(t, tbl, 1, "a", rowMaxBytes, false)
	k1, v1, err := access.Table{Def: tbl}.EncodeRow([]types.Value{types.Int64Value(1), types.StringValue(first)})
	if err != nil {
		t.Fatal(err)
	}
	second := blobBody(t, tbl, 2, "b", statementMemoryMaxBytes-len(k1)-len(v1)-idsSize(1, 2), true)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.batch(t, sqlStep(createBlobs))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (1, ?)", stringValue(first)))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (2, ?)", stringValue(second)))

			const sorted = "SELECT id FROM blobs ORDER BY body"
			idColumn := []*osmiav1.Column{{Name: "id", Type: "INT64"}}
			cl.checkBoth(t, sorted, nil, idColumn, []*osmiav1.Row{values(int64Value(1)), values(int64Value(2))}, true)
			t.Logf("covers limit/at 1 つの文の作業メモリ")

			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (3, 'c')"))
			want := failure{code: connect.CodeResourceExhausted, reason: "SIZE_LIMIT_EXCEEDED", metadata: map[string]string{"limit": "statement_memory"}}
			cl.fails(t, want, sqlStep(sorted))
			got, _ := cl.query(t, &osmiav1.QueryRequest{Sql: sorted})
			checkFailure(t, "Query of "+sorted, got, want)
			three := []*osmiav1.Row{values(int64Value(1)), values(int64Value(2)), values(int64Value(3))}
			cl.checkBoth(t, "SELECT id FROM blobs ORDER BY id", nil, idColumn, three, true)
			cl.checkBoth(t, "SELECT id FROM blobs WHERE id >= 2 ORDER BY body DESC", nil, idColumn, []*osmiav1.Row{values(int64Value(3)), values(int64Value(2))}, true)
			t.Logf("covers limit/over 1 つの文の作業メモリ")
			t.Logf("covers metadata_value limit=statement_memory")
		},
	})
}

// A SELECT whose rows ExecuteTx returns, a DELETE, and an UPDATE hold their
// rows until they end, and the working memory of the statement counts them.
// Each statement runs with exactly 64 MiB of rows, and fails with one byte
// more with SIZE_LIMIT_EXCEEDED and limit=statement_memory. The failed batch
// writes nothing. ExecuteTx counts the values that it keeps for the result,
// the ids, over the rows that the SELECT holds to sort them; Query streams
// the result, and does not count it. The UPDATE counts the row before and
// the row after.
func TestTheRowsThatAStatementCollectsCountInTheWorkingMemory(t *testing.T) {
	parallel(t)
	// The combinations share the bodies, which are large.
	tbl := blobsTable(t)
	first := blobBody(t, tbl, 1, "a", rowMaxBytes, false)
	k1, v1, err := access.Table{Def: tbl}.EncodeRow([]types.Value{types.Int64Value(1), types.StringValue(first)})
	if err != nil {
		t.Fatal(err)
	}
	s1 := len(k1) + len(v1)
	// The rows 1 and 2 have 64 MiB together, and the rows 1 and 3 one byte
	// more: as a DELETE holds them, or, with second and third, with their
	// ids in the result of a SELECT.
	second := blobBody(t, tbl, 2, "b", statementMemoryMaxBytes-s1-idsSize(1, 2), true)
	third := blobBody(t, tbl, 3, "c", statementMemoryMaxBytes-s1-idsSize(1, 3)+1, true)
	secondDeleted := blobBody(t, tbl, 2, "d", statementMemoryMaxBytes-s1, true)
	thirdDeleted := blobBody(t, tbl, 3, "e", statementMemoryMaxBytes-s1+1, true)
	// An UPDATE of the row 1 to the body at holds 64 MiB: the row before
	// and the row after. The body over makes the row after one byte larger.
	at := blobBody(t, tbl, 1, "u", statementMemoryMaxBytes-s1-len(k1), false)
	over := blobBody(t, tbl, 1, "v", statementMemoryMaxBytes-s1-len(k1)+1, false)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.batch(t, sqlStep(createBlobs))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (1, ?)", stringValue(first)))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (2, ?)", stringValue(second)))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (3, ?)", stringValue(third)))
			want := failure{code: connect.CodeResourceExhausted, reason: "SIZE_LIMIT_EXCEEDED", metadata: map[string]string{"limit": "statement_memory"}}
			idColumn := []*osmiav1.Column{{Name: "id", Type: "INT64"}}

			const selectOver = "SELECT id FROM blobs WHERE id <> 2 ORDER BY body"
			cl.fails(t, want, sqlStep(selectOver))
			got, res := cl.query(t, &osmiav1.QueryRequest{Sql: selectOver})
			if got.code != 0 {
				t.Fatalf("Query of %s = %v, want the rows", selectOver, got)
			}
			checkRowSet(t, "Query of "+selectOver, res.GetColumns(), res.GetRows(), idColumn, []*osmiav1.Row{values(int64Value(1)), values(int64Value(3))}, true)
			const selectAt = "SELECT id FROM blobs WHERE id <> 3 ORDER BY body"
			r := cl.batch(t, sqlStep(selectAt))[0]
			checkResult(t, "ExecuteTx of "+selectAt, r, idColumn, []*osmiav1.Row{values(int64Value(1)), values(int64Value(2))}, true)

			cl.batch(t, sqlStep("DELETE FROM blobs WHERE id >= 2"))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (2, ?)", stringValue(secondDeleted)))
			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (3, ?)", stringValue(thirdDeleted)))
			cl.fails(t, want, sqlStep("DELETE FROM blobs WHERE id <> 2"))
			if r := cl.batch(t, sqlStep("DELETE FROM blobs WHERE id <> 3"))[0]; r.GetCount() != 2 {
				t.Errorf("DELETE of the rows 1 and 2 has the count %d, want 2", r.GetCount())
			}

			cl.batch(t, sqlStep("INSERT INTO blobs VALUES (1, ?)", stringValue(first)))
			cl.fails(t, want, sqlStep("UPDATE blobs SET body = ? WHERE id = 1", stringValue(over)))
			if r := cl.batch(t, sqlStep("UPDATE blobs SET body = ? WHERE id = 1", stringValue(at)))[0]; r.GetCount() != 1 {
				t.Errorf("UPDATE of the row 1 has the count %d, want 1", r.GetCount())
			}
			cl.checkBoth(t, "SELECT id FROM blobs WHERE body = ?", []*osmiav1.Value{stringValue(at)}, idColumn, []*osmiav1.Row{values(int64Value(1))}, true)
			t.Logf("covers limit/at 1 つの文の作業メモリ")
			t.Logf("covers limit/over 1 つの文の作業メモリ")
		},
	})
}

// idsSize returns the size of the values ids in the result of a statement,
// as the working memory of the statement counts them.
func idsSize(ids ...int64) int {
	n := 0
	for _, id := range ids {
		n += access.ValuesSize([]types.Value{types.Int64Value(id)})
	}
	return n
}
