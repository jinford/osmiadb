package conformance

import (
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// TRUNCATE TABLE removes every row of the table: the rows of the snapshot,
// and the rows that the batch wrote before it. A row that the batch writes
// after it stays, also with the primary key of a removed row, and the later
// statements of the batch read only those rows. The statement has the count
// 0 and no rows. The table stays, and the other tables keep their rows. A
// later batch and a Query see the commit, and so does a server that keeps
// its data on the disk after it starts again. A batch that fails after
// TRUNCATE TABLE removes nothing. TRUNCATE TABLE of a table that does not
// exist fails with OBJECT_NOT_FOUND.
func TestTruncateTableRemovesEveryRowOfTheTable(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.batch(t,
				sqlStep(createNotes),
				sqlStep(createTags),
				sqlStep("INSERT INTO notes VALUES (1, 'a'), (2, 'b')"),
				sqlStep("INSERT INTO tags VALUES ('x')"),
			)
			res := cl.batch(t,
				sqlStep("INSERT INTO notes VALUES (3, 'c')"),
				sqlStep("TRUNCATE TABLE notes"),
				sqlStep("SELECT * FROM notes"),
				sqlStep("INSERT INTO notes VALUES (1, 'd'), (4, 'e')"),
				sqlStep("SELECT * FROM notes"),
			)
			if res[1].GetCount() != 0 || res[1].GetRows() != nil {
				t.Errorf("the result of TRUNCATE TABLE is %v, want the count 0 and no rows", res[1])
			}
			checkResult(t, "SELECT after TRUNCATE TABLE", res[2], notesColumns, nil, false)
			after := []*osmiav1.Row{note(1, "d"), note(4, "e")}
			checkResult(t, "SELECT after the INSERT that follows TRUNCATE TABLE", res[4], notesColumns, after, false)

			cl.fails(t, failure{code: connect.CodeAlreadyExists, reason: "UNIQUE_VIOLATION", metadata: map[string]string{"table": "public.notes", "constraint": "_pkey"}},
				sqlStep("TRUNCATE TABLE notes"),
				sqlStep("INSERT INTO notes VALUES (5, 'f')"),
				sqlStep("INSERT INTO notes VALUES (5, 'g')"))
			cl.fails(t, missingTable("gone"), sqlStep("TRUNCATE TABLE gone"))

			check := func(cl *client) {
				t.Helper()
				cl.checkBoth(t, "SELECT * FROM notes", nil, notesColumns, after, false)
				cl.checkBoth(t, "SELECT * FROM tags", nil, tagsColumns, []*osmiav1.Row{values(stringValue("x"))}, false)
			}
			check(cl)
			if c.configuration == configSingleNode {
				s = s.restart(t)
				check(newClient(t, s, c.entryPoint))
			}
		},
	})
}
