package harness

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// scriptState runs scriptRequests on a server, and returns the content of
// the Table / State layer that the server kept at its stop, with a copy of
// its map of the tables.
func scriptState(t *testing.T) Model {
	t.Helper()
	_, _, m := runScript(t, scriptRequests(), scriptOutcomes)
	m.Tables = maps.Clone(m.Tables)
	return m
}

// tableOf returns the definition of the table name of the namespace public
// in the state m.
func tableOf(t *testing.T, m Model, name string) *catalog.Table {
	t.Helper()
	target, err := catalog.DecodeNameTarget([]byte(m.Tables[string(catalog.NameKey(catalog.PublicID, name))]))
	if err != nil {
		t.Fatalf("the state has no name %s: %v", name, err)
	}
	d, err := catalog.DecodeDescriptor(target.ID, []byte(m.Tables[string(catalog.DescriptorKey(target.ID))]))
	if err != nil {
		t.Fatal(err)
	}
	return d.(*catalog.Table)
}

// withNull returns the value of the row of tbl with the key and the value,
// with NULL in the column col.
func withNull(t *testing.T, tbl *catalog.Table, key, value []byte, col string) []byte {
	t.Helper()
	row, err := access.Table{Def: tbl}.DecodeRow(key, value)
	if err != nil {
		t.Fatal(err)
	}
	i, ok := tbl.ColumnIndexByName(col)
	if !ok {
		t.Fatalf("the table %d has no column %s", tbl.ID, col)
	}
	row[i] = types.Null()
	_, out, err := access.Table{Def: nullable(tbl)}.EncodeRow(row)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// stateReports fails the test unless vs has a violation of TX-5 whose
// message has each of words.
func stateReports(t *testing.T, vs []Violation, words ...string) {
	t.Helper()
	for _, v := range vs {
		found := v.Invariant == "TX-5" && v.Check == CheckNameState
		for _, w := range words {
			found = found && strings.Contains(v.Message, w)
		}
		if found {
			return
		}
	}
	t.Errorf("the check reported %v, want a violation of TX-5 with %q", vs, words)
}

func TestCheckStateFindsNoViolationInTheScript(t *testing.T) {
	if vs := CheckState(scriptState(t)); len(vs) > 0 {
		t.Errorf("CheckState reported %v on the state of the script, want none", vs)
	}
}

func TestCheckStateReportsANullInAColumnThatDoesNotAllowNull(t *testing.T) {
	m := scriptState(t)
	t0 := tableOf(t, m, "t0")
	key, err := access.Table{Def: t0}.RowKey([]types.Value{types.Int64Value(1)})
	if err != nil {
		t.Fatal(err)
	}
	m.Tables[string(key)] = string(withNull(t, t0, key, []byte(m.Tables[string(key)]), "n"))
	stateReports(t, CheckState(m), "of the table t0 has NULL in the columns n")
}

func TestCheckStateReportsARowWhoseKeyIsNotAPrimaryKey(t *testing.T) {
	m := scriptState(t)
	t0 := tableOf(t, m, "t0")
	key, err := access.Table{Def: t0}.RowKey([]types.Value{types.Int64Value(1)})
	if err != nil {
		t.Fatal(err)
	}
	// The key has a byte after the primary key.
	m.Tables[string(key)+"\x00"] = m.Tables[string(key)]
	stateReports(t, CheckState(m), "of the table t0 does not decode", "after the primary key")
}

func TestCheckStateReportsRowsAndANameOfATableWithoutADescriptor(t *testing.T) {
	m := scriptState(t)
	t1 := tableOf(t, m, "t1")
	delete(m.Tables, string(catalog.DescriptorKey(t1.ID)))
	vs := CheckState(m)
	stateReports(t, vs, "the name t1 names the table", "which has no descriptor")
	stateReports(t, vs, "the state has rows of the table", "which has no descriptor: 1 rows")
}

func TestCheckTransactionsReportsAnEntryThatWritesANullInAColumnThatDoesNotAllowNull(t *testing.T) {
	ops, commits, m := runScript(t, scriptRequests(), scriptOutcomes)
	commits = slices.Clone(commits)
	t0 := tableOf(t, m, "t0")
	a := commitOf(t, commits, 2)
	commits[a] = editEntry(t, commits[a], func(mutations []logentry.Mutation) []logentry.Mutation {
		for i, eff := range mutations {
			if p, ok := eff.(logentry.TablePut); ok && access.RowSpan(t0.ID).Contains(p.Key) {
				mutations[i] = logentry.TablePut{Key: p.Key, Value: withNull(t, t0, p.Key, p.Value, "w")}
				break
			}
		}
		return mutations
	})
	vs, err := CheckTransactions(ops, commits)
	if err != nil {
		t.Fatal(err)
	}
	stateReports(t, vs, "the committed entry at LSN", "has NULL in the columns w")
}
