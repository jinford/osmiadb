package conformance

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// The tests in this file put a batch with DDL, or a batch whose table
// another batch drops, in a chosen order with the hold point of the
// test-only build: batch A runs and waits before its commit, and batch B
// runs and commits in that time.

// A batch that creates a table, inserts into it, and drops another table
// changes nothing that another batch or a Query sees before its commit.
// After the commit, both see the table that it created, and not the table
// that it dropped.
func TestADefinitionChangesForOthersAtItsCommit(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          batchOnly("the held request contains DDL, which runs only over ExecuteTx"),
		run: func(t *testing.T, c combination) {
			s, control := startControlledIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t, sqlStep(createNotes))
			cl.batch(t, sqlStep("INSERT INTO notes (id, body) VALUES (1, 'a')"))
			a := sqlBatch(createTags, "DROP TABLE notes")
			got, _ := heldBatch(t, cl, control, a, func() {
				q, _ := cl.query(t, &osmiav1.QueryRequest{Sql: "SELECT * FROM tags"})
				checkFailure(t, "Query of a table that a batch in progress created", q, missingTable("tags"))
				cl.fails(t, missingTable("tags"), sqlStep("SELECT * FROM tags"))
				cl.checkBoth(t, "SELECT * FROM notes", nil, notesColumns, []*osmiav1.Row{note(1, "a")}, false)
			})
			if got.code != 0 {
				t.Fatalf("batch A = %v, want its results", got)
			}
			cl.checkBoth(t, "SELECT * FROM tags", nil, tagsColumns, nil, false)
			q, _ := cl.query(t, &osmiav1.QueryRequest{Sql: "SELECT * FROM notes"})
			checkFailure(t, "Query of a table that a committed batch dropped", q, missingTable("notes"))
		},
	})
}

// A batch that wrote rows of a table, which another batch dropped after the
// snapshot of the first, fails with OBJECT_NOT_FOUND, with the type and the
// name of the table. The server does not run it again, also when the other
// batch created a table of the same name, and does not count a conflict.
func TestADropFailsTheBatchesThatWroteTheTable(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s, control := startControlledIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t, sqlStep(createNotes), sqlStep(createTags))
			cl.batch(t, sqlStep("INSERT INTO notes (id, body) VALUES (1, 'a')"))
			before := batchTxCounts(t, s)
			for _, a := range []*osmiav1.ExecuteTxRequest{
				sqlBatch("INSERT INTO notes (id, body) VALUES (2, 'b')"),
				sqlBatch("UPDATE notes SET body = 'c' WHERE id = 1"),
				sqlBatch("SELECT * FROM tags", "DELETE FROM notes WHERE id = 1"),
				sqlBatch("TRUNCATE TABLE notes"),
			} {
				got, _ := heldBatch(t, cl, control, a, func() {
					cl.execDDL(t, sqlStep("DROP TABLE notes"), sqlStep(createNotes))
				})
				checkFailure(t, "a batch that wrote rows of a table that another batch dropped", got, missingTable("notes"))
				cl.checkBoth(t, "SELECT * FROM notes", nil, notesColumns, nil, false)
				cl.batch(t, sqlStep("INSERT INTO notes (id, body) VALUES (1, 'a')"))
			}
			if after := batchTxCounts(t, s); after.conflicts != before.conflicts {
				t.Errorf("the server counted %v conflicts, want none", after.conflicts-before.conflicts)
			}
		},
	})
}

// A batch that read a table, which another batch dropped after the snapshot
// of the first, and wrote another table, conflicts with the drop: in the
// commit order, its read comes after the drop. The server runs it again from
// a snapshot after the drop, so the statement that read the table fails with
// OBJECT_NOT_FOUND, with the type and the name of the table and the index of
// the statement, and the other table gets no row. A statement that read no
// key of the table, because its range of keys is empty, conflicts too. The
// server counts each conflict. When the other batch created a table of the
// same name, the batch runs again on the new table and commits. A batch
// that read the dropped table and wrote nothing commits with the rows that
// it read.
func TestADropConflictsWithTheBatchesThatReadTheTable(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s, control := startControlledIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t, sqlStep(createTags))
			for i, read := range []string{
				"SELECT * FROM notes",
				"UPDATE notes SET body = 'c' WHERE id = 9",
				"SELECT * FROM notes WHERE id > 5 AND id < 3",
			} {
				cl.execDDL(t, sqlStep(createNotes))
				cl.batch(t, sqlStep("INSERT INTO notes (id, body) VALUES (1, 'a')"))
				before := batchTxCounts(t, s)
				a := sqlBatch(read, fmt.Sprintf("INSERT INTO tags (name) VALUES ('r%d')", i))
				got, _ := heldBatch(t, cl, control, a, func() {
					cl.execDDL(t, sqlStep("DROP TABLE notes"))
				})
				want := missingTable("notes")
				want.metadata["stepIndex"] = "0"
				checkFailure(t, "a batch that read a table that another batch dropped, and wrote another table: "+read, got, want)
				cl.checkBoth(t, "SELECT * FROM tags", nil, tagsColumns, nil, false)
				if after := batchTxCounts(t, s); after.conflicts != before.conflicts+1 {
					t.Errorf("%s: the server counted %v conflicts, want 1", read, after.conflicts-before.conflicts)
				}
			}

			cl.execDDL(t, sqlStep(createNotes))
			cl.batch(t, sqlStep("INSERT INTO notes (id, body) VALUES (1, 'a')"))
			a := sqlBatch("SELECT * FROM notes", "INSERT INTO tags (name) VALUES ('s')")
			got, res := heldBatch(t, cl, control, a, func() {
				cl.execDDL(t, sqlStep("DROP TABLE notes"), sqlStep(createNotes))
				cl.batch(t, sqlStep("INSERT INTO notes (id, body) VALUES (2, 'b')"))
			})
			if got.code != 0 || len(res.GetResults()) != 2 {
				t.Fatalf("a batch that read a table that another batch dropped and created again = %v, want its results", got)
			}
			checkResult(t, "the SELECT of the batch that ran again", res.GetResults()[0], notesColumns, []*osmiav1.Row{note(2, "b")}, false)
			cl.checkBoth(t, "SELECT * FROM tags", nil, tagsColumns, []*osmiav1.Row{values(stringValue("s"))}, false)

			before := batchTxCounts(t, s)
			got, res = heldBatch(t, cl, control, sqlBatch("SELECT * FROM notes", "DELETE FROM tags WHERE name = 'none'"), func() {
				cl.execDDL(t, sqlStep("DROP TABLE notes"))
			})
			if got.code != 0 || len(res.GetResults()) != 2 {
				t.Fatalf("a batch that read a table that another batch dropped, and wrote nothing, = %v, want its results", got)
			}
			checkResult(t, "the SELECT of the batch that wrote nothing", res.GetResults()[0], notesColumns, []*osmiav1.Row{note(2, "b")}, false)
			if after := batchTxCounts(t, s); after.conflicts != before.conflicts {
				t.Errorf("the batch that wrote nothing: the server counted %v conflicts, want none", after.conflicts-before.conflicts)
			}
		},
	})
}

// Two batches that create tables of different names at the same time both
// commit, without a conflict, and each table keeps its rows. Two batches
// that create tables of one name conflict: the server runs the second again,
// and it fails with OBJECT_ALREADY_EXISTS, with the type and the name of the
// table.
func TestBatchesCreateTablesAtTheSameTime(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          batchOnly("it holds a batch at a point of the path of a batch, and counts the metrics of BATCH_TX"),
		run: func(t *testing.T, c combination) {
			s, control := startControlledIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			before := batchTxCounts(t, s)
			a := sqlBatch("CREATE TABLE x (id INT64, PRIMARY KEY (id))")
			got, _ := heldBatch(t, cl, control, a, func() {
				cl.execDDL(t, sqlStep("CREATE TABLE y (id INT64, PRIMARY KEY (id))"))
			})
			if got.code != 0 {
				t.Fatalf("batch A = %v, want its results", got)
			}
			if after := batchTxCounts(t, s); after.conflicts != before.conflicts {
				t.Errorf("the server counted %v conflicts, want none", after.conflicts-before.conflicts)
			}
			cl.batch(t, sqlStep("INSERT INTO x (id) VALUES (1)"), sqlStep("INSERT INTO y (id) VALUES (2)"))
			idColumn := []*osmiav1.Column{{Name: "id", Type: "INT64"}}
			cl.checkBoth(t, "SELECT * FROM x", nil, idColumn, int64Rows(1), false)
			cl.checkBoth(t, "SELECT * FROM y", nil, idColumn, int64Rows(2), false)

			got, _ = heldBatch(t, cl, control, sqlBatch("CREATE TABLE z (id INT64, PRIMARY KEY (id))"), func() {
				cl.execDDL(t, sqlStep("CREATE TABLE z (k STRING, PRIMARY KEY (k))"))
			})
			checkFailure(t, "the second of two batches that create the table z", got,
				failure{code: connect.CodeAlreadyExists, reason: "OBJECT_ALREADY_EXISTS", metadata: map[string]string{"objectType": "table", "objectName": "public.z", "stepIndex": "0"}})
			cl.checkBoth(t, "SELECT * FROM z", nil, []*osmiav1.Column{{Name: "k", Type: "STRING"}}, nil, false)
		},
	})
}

// A batch with DDL has the limit of the writes of any batch. The rows that
// DROP TABLE deletes do not count in it: a table whose keys alone have more
// bytes than the limit drops in one batch. A delete of each row would count
// the bytes of each key.
func TestADropDoesNotCountTheRowsThatItDeletes(t *testing.T) {
	parallel(t)
	tab := stringKeyTable(t, wideNullColumns)
	over := idsOfSize(t, "o", maxTxWriteBytes+1, func(id string) int {
		_, all := rowBytes(t, tab, id)
		return all
	})
	// Each batch inserts keysPerBatch rows whose keys have about 4 KB, so
	// that the record of its reads stays under its limit. The keys of all
	// the batches have more bytes than the limit of the writes.
	const (
		keysPerBatch = 1000
		batches      = maxTxWriteBytes/(keysPerBatch*4000) + 1
		rowsPerStep  = 100
	)
	var requests []*osmiav1.ExecuteTxRequest
	for b := range batches {
		req := &osmiav1.ExecuteTxRequest{}
		for first := 0; first < keysPerBatch; first += rowsPerStep {
			step := &osmiav1.SqlStep{Sql: "INSERT INTO keys (k) VALUES (?)" + strings.Repeat(", (?)", rowsPerStep-1)}
			for i := range rowsPerStep {
				step.Params = append(step.Params, stringValue(fmt.Sprintf("%03d%04d", b, first+i)+strings.Repeat("k", 3993)))
			}
			req.Statements = append(req.Statements, step)
		}
		requests = append(requests, req)
	}
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		large:          true,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t, sqlStep(createWide()))
			got := cl.executeTx(t, sqlBatch(insertWide(over)))
			if got.code != connect.CodeResourceExhausted || got.reason != "TX_TOO_LARGE" || !maps.Equal(got.metadata, map[string]string{"stepIndex": "0", "limit": "writes"}) {
				t.Fatalf("a batch that writes more than the limit = %v, want RESOURCE_EXHAUSTED with TX_TOO_LARGE and limit=writes at the step 0", got)
			}
			cl.execDDL(t, sqlStep("CREATE TABLE keys (k STRING, PRIMARY KEY (k))"))
			for _, req := range requests {
				if got := cl.executeTx(t, req); got.code != 0 {
					t.Fatalf("a batch of %d rows = %v, want its results", keysPerBatch, got)
				}
			}
			cl.execDDL(t, sqlStep("DROP TABLE keys"))
			cl.fails(t, missingTable("keys"), sqlStep("SELECT k FROM keys"))
		},
	})
}
