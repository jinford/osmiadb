package harness

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// errorFailures are the failures of the errors that checkErrors checks: the
// errors of the evaluation of the expressions.
const errorFailures = failRange | failZero | failInvalid

// checkErrors checks the error of each request that failed with the reason
// of an error of an expression: VALUE_OUT_OF_RANGE, DIVISION_BY_ZERO, or
// INVALID_VALUE. The statements of the request run on the states that it can
// have read, as in checkReads, and one of them gives an error with that
// reason. The load causes these errors only with such statements. A request whose statements give no such error on any of those
// states read a state that no commit made, or computed another value than
// the rules give: a violation of TX-4. The checks run the requests whose
// statements read and write rows, and leave out the insert of the marker,
// which reads nothing.
func (c *txChecker) checkErrors() error {
	done := c.done()
	for i, op := range c.ops {
		want := failureOf(op.Reason) & errorFailures
		if op.Outcome != Fail || want == 0 || replayed(op) {
			continue
		}
		var stmts []int
		names := map[string]bool{}
		runs := true
		for j, s := range c.statements[i] {
			name, ok := rowStatement(s)
			switch {
			case !ok:
				runs = false
			case name == markerTable:
				continue
			case name != "":
				names[name] = true
			}
			stmts = append(stmts, j)
		}
		if !runs {
			c.add("", "operation %d failed with %s, which the load causes only with statements that read and write rows", op.ID, op.Reason)
			continue
		}
		lower, upper, _ := c.window(i, done)
		tables := slices.Sorted(maps.Keys(names))
		var got failures
		for _, lsn := range c.model.tableChanges(tables, lower, upper) {
			f, err := c.errorsAt(i, stmts, tables, lsn)
			if err != nil {
				return fmt.Errorf("operation %d: %w", op.ID, err)
			}
			if got |= f; got&want != 0 {
				break
			}
		}
		if got&want == 0 {
			c.add("TX-4", "operation %d failed with %s, and its statements give that error on no committed state from LSN %d to LSN %d: they can give %s", op.ID, op.Reason, lower, upper, got&errorFailures)
		}
	}
	return nil
}

// rowStatement returns the name of the table of a statement that reads or
// writes rows, or "" for a read without FROM. ok is false for another
// statement.
func rowStatement(s syntax.Statement) (name string, ok bool) {
	switch s := s.(type) {
	case *syntax.Query:
		spec, err := readOf(s)
		return spec.table, err == nil
	case *syntax.Insert:
		return s.Table.Name.Name, s.Values != nil
	case *syntax.Update:
		return s.Table.Name.Name, true
	case *syntax.Delete:
		if s.Table == nil {
			return "", false
		}
		return s.Table.Name.Name, true
	}
	return "", false
}

// errorsAt returns the reasons of the errors that the statements stmts of
// operation i can give on the state at lsn of the tables: of each statement
// up to the first that fails.
func (c *txChecker) errorsAt(i int, stmts []int, tables []string, lsn logentry.LSN) (failures, error) {
	op := c.ops[i]
	b := newBatchRun(c.model.stateAt(tables, lsn), &entryChanges{}, op.Request.Tenant)
	for _, j := range stmts {
		_, err := b.run(c.statements[i][j], op.Request.Steps[j].Params)
		if errors.Is(err, errNotRun) {
			return 0, fmt.Errorf("statement %d: %w", j, err)
		}
		if fe, ok := errors.AsType[*failError](err); ok {
			return b.fails | fe.fails, nil
		}
		if err != nil {
			break
		}
	}
	return b.fails, nil
}

// stateAt returns a model that holds the tables of the names at lsn, for
// the statements that read and write their rows. The keys of the rows are
// the texts of their keys.
func (m *txModel) stateAt(names []string, lsn logentry.LSN) *txModel {
	s := newTxModel()
	for _, name := range names {
		v := m.version(name, lsn)
		if v.table == nil {
			continue
		}
		s.names[name], s.tables[v.table.ID] = v.table.ID, v.table
		for _, r := range v.keyed("") {
			s.putRow(v.table.ID, r.key, storedRow{key: r.key, values: r.row})
		}
	}
	return s
}

// tableChanges returns the LSNs from lower to upper at which the state of a
// table of the names can differ from the LSN before: lower, and each LSN
// after it up to upper at which a version starts.
func (m *txModel) tableChanges(names []string, lower, upper logentry.LSN) []logentry.LSN {
	obs := make([]observation, len(names))
	for k, name := range names {
		obs[k].spec.table = name
	}
	return m.changes(obs, lower, upper)
}
