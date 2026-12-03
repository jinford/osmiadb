package conformance

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/test/querygen"
)

// The sizes of TestIndexesGiveTheRowsOfTablesWithoutThem: the rounds, and
// in each round, the rows that it inserts into each table, the writes, and
// the queries.
const (
	indexRounds  = 3
	indexInserts = 4
	indexWrites  = 15
	indexQueries = 70
)

// indexKeyKinds are the kinds of the keys that the reads of the queries of
// TestIndexesGiveTheRowsOfTablesWithoutThem must choose, by the key_type of
// EXPLAIN, a multi-valued index for an index whose range begins at an
// Array column, and the primary key of a link for a primary key whose range
// begins at a link, which makes it the reverse key of the link.
var indexKeyKinds = []string{"PRIMARY KEY", "UNIQUE", "INDEX", "multi-valued INDEX", "REF", "PRIMARY KEY of a link"}

// An index, a unique constraint, and the reverse key of a link do not
// change the rows of a read. A generator makes two sets of tables with the
// same columns. The tables of one set have secondary indexes of one and of
// two columns, in ascending and descending order, multi-valued indexes on
// Array columns, unique constraints, and links, with their reverse keys, one
// of which is a primary key that begins with its link. The
// tables of the other set have only their primary keys, and an INT64
// column in the place of each link. The same rows go into both sets, and
// the same writes change them: an UPDATE of one row that changes its keys
// and its links, a DELETE of one row, and an UPDATE and a DELETE whose
// conditions choose their rows, which return the same rows on both sets.
// Then generated queries give the same rows on both sets. Their conditions
// have each form that narrows a read: '=', IN with values and with a
// query, IS NULL, the comparisons, BETWEEN, has, has_any, and has_all, on
// the columns of the keys, and on the links, and forms that narrow nothing.
// A query follows a link with a path on the set with indexes, and with a
// subquery that reads the target by its primary key on the other set. It
// reads the rows that name its row with EXISTS, ARRAY(<query>), and a
// count. ORDER BY with LIMIT orders by a column and the primary key, so the
// rows compare in their order. The test fails when the reads of the queries
// on the set with indexes do not choose each kind of key.
func TestIndexesGiveTheRowsOfTablesWithoutThem(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          batchOnly("it writes its rows in batches, and runs its queries with Query, whose rows do not depend on the send mode"),
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			g := querygen.NewIndexGen(newGenerator(t).r)
			var create []*osmiav1.SqlStep
			for _, tw := range g.Create() {
				create = append(create, twinSteps(tw)...)
			}
			cl.batch(t, create...)
			keys := map[string]int{}
			for range indexRounds {
				var inserts []*osmiav1.SqlStep
				for _, tw := range g.Insert(indexInserts) {
					inserts = append(inserts, twinSteps(tw)...)
				}
				cl.batch(t, inserts...)
				for range indexWrites {
					tw := g.Write()
					res := cl.batch(t, twinSteps(tw)...)
					what := func() string { return fmt.Sprintf("the write %s and the write %s", tw.Indexed, tw.Plain) }
					if res[0].GetCount() != res[1].GetCount() {
						t.Errorf("%s: the counts %d and %d, want them equal", what(), res[0].GetCount(), res[1].GetCount())
					}
					checkTwinRows(t, what, false, res[0].GetRows().GetRows(), res[1].GetRows().GetRows())
				}
				for range indexQueries {
					tw := g.Query()
					checkTwinQuery(t, cl, tw)
					countKeys(t, cl, tw.Indexed, keys)
				}
			}
			t.Logf("the reads of the queries chose the keys %v", keys)
			for _, k := range indexKeyKinds {
				if keys[k] == 0 {
					t.Errorf("no read of a query chose a key of the kind %s", k)
				}
			}
		},
	})
}

// twinSteps returns the steps of the forms of tw: the form for the tables
// without indexes, when it has one, after the form for the tables with
// them.
func twinSteps(tw querygen.Twin) []*osmiav1.SqlStep {
	steps := []*osmiav1.SqlStep{sqlStep(tw.Indexed)}
	if tw.Plain != "" {
		steps = append(steps, sqlStep(tw.Plain))
	}
	return steps
}

// checkTwinQuery runs the two forms of the query tw with Query, and checks
// that they give the same rows.
func checkTwinQuery(t *testing.T, cl *client, tw querygen.Twin) {
	t.Helper()
	what := func() string { return fmt.Sprintf("the query %s and the query %s", tw.Indexed, tw.Plain) }
	got, res := cl.query(t, &osmiav1.QueryRequest{Sql: tw.Indexed})
	want, wantRes := cl.query(t, &osmiav1.QueryRequest{Sql: tw.Plain})
	if got.code != 0 || want.code != 0 {
		t.Errorf("%s: %v and %v, want their rows", what(), got, want)
		return
	}
	checkTwinRows(t, what, tw.Ordered, res.GetRows(), wantRes.GetRows())
}

// checkTwinRows checks that the rows got of the form for the tables with
// indexes are the rows want of the other form: in the same order when
// ordered is true, and as multisets otherwise.
func checkTwinRows(t *testing.T, what func() string, ordered bool, got, want []*osmiav1.Row) {
	t.Helper()
	gotKeys, wantKeys := rowKeys(t, got), rowKeys(t, want)
	if !ordered {
		slices.Sort(gotKeys)
		slices.Sort(wantKeys)
	}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Errorf("%s: the tables with indexes give the rows\n%s\nand the tables without them\n%s", what(), strings.Join(gotKeys, "\n"), strings.Join(wantKeys, "\n"))
	}
}

// countKeys adds to keys the kind of the key of each read of the query sql
// that EXPLAIN shows, besides the reads by the primary key without a range.
func countKeys(t *testing.T, cl *client, sql string, keys map[string]int) {
	t.Helper()
	got, res := cl.query(t, &osmiav1.QueryRequest{Sql: "EXPLAIN " + sql})
	if got.code != 0 {
		t.Errorf("EXPLAIN %s = %v, want its rows", sql, got)
		return
	}
	for _, row := range res.GetRows() {
		vs := row.GetValues()
		kind := vs[3].GetStringValue()
		cols := vs[5].GetArrayValue().GetValues()
		switch {
		case len(cols) == 0:
			continue
		case kind == "INDEX" && slices.Contains([]string{"tags", "names"}, cols[0].GetStringValue()):
			kind = "multi-valued INDEX"
		case kind == "PRIMARY KEY" && cols[0].GetStringValue() == querygen.KeyLink:
			kind = "PRIMARY KEY of a link"
		}
		keys[kind]++
	}
}
