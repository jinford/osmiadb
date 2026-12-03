package harness

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// CheckTransactions checks TX-1 and TX-2 at the unit of a transaction, and
// TX-4, on the history of the requests of the load of a server. ops is the
// history. commits are the committed entries in LSN order, from the first
// entry, as the data directory holds them.
//
// A batch that writes has a marker: the key of the row that it inserts into
// markerTable. The marker in a committed entry names the batch of the entry.
// The statements of the batch run on the state before the entry, as the
// server runs them, and give the writes that the entry must have. An
// interactive transaction is a batch for these checks: its statements are
// the statements that its client sent, and its reads are those that the
// server answered, whatever its outcome.
//
//   - TX-1: the marker of a batch that succeeded is committed. A read after a
//     restart sees the mutations of the batches that succeeded before it.
//   - TX-2: the marker of a batch that failed is not committed, and no
//     marker is committed twice. A committed entry has the marker of one
//     batch, a write at each key and only at the keys that the statements
//     of the batch write, and a delete of each range and only of the ranges
//     that they delete. An entry without a marker writes no table and no
//     name of a table.
//   - TX-4: each read sees the state at one LSN, which is not before the
//     commit of any batch that succeeded before the read started. A read is
//     a SELECT of a batch that succeeded, a Query that succeeded, and a
//     Query that found no table.
//   - TN-1: the committed entry of a batch with a tenant ID writes and
//     deletes only rows of that tenant in the tables with a tenant column,
//     and a read with a tenant ID that succeeded returns only rows of that
//     tenant of such a table.
//   - TN-2: a read that succeeded after the commit of PURGE TENANT returns
//     no row of the tenant that a batch committed before the purge wrote.
//
// A committed batch whose statement fails on the state before its entry,
// whose read returned other rows than that state has, or whose entry writes
// another value than its statements, is a violation of TX-3: the batch does
// not give the result of the run of the batches one at a time, in the commit
// order. A row that a committed entry writes and that breaks a rule of
// CheckState is a violation of TX-5. An error with the code INTERNAL is a
// violation of no single invariant.
//
// CheckTransactions returns an error when it cannot read the history or the
// commits: when a request is not a request of the load, when two batches
// have the same marker, when an entry cannot be decoded, or when a statement
// or an expression has a form that the checks do not run.
func CheckTransactions(ops []Op, commits []Commit) ([]Violation, error) {
	c, err := checkTransactions(ops, commits)
	if err != nil {
		return nil, err
	}
	return c.violations, nil
}

// checkTransactions runs the checks of CheckTransactions, and returns the
// checker with what it read.
func checkTransactions(ops []Op, commits []Commit) (*txChecker, error) {
	c := &txChecker{ops: ops, model: newTxModel(), byMarker: map[int64]int{}, marker: make([]int64, len(ops)), committed: map[int][]logentry.LSN{}, leaderTime: map[logentry.LSN]time.Time{}}
	if err := c.readRequests(); err != nil {
		return nil, err
	}
	for _, cm := range commits {
		if err := c.apply(cm); err != nil {
			return nil, err
		}
	}
	c.checkOutcomes()
	c.checkKeys(c.done())
	if err := c.checkReads(); err != nil {
		return nil, err
	}
	c.checkTenantReads()
	c.checkPurgedReads()
	return c, nil
}

// txChecker holds what CheckTransactions has read so far.
type txChecker struct {
	ops   []Op
	model *txModel
	// statements holds the parsed statements of the request of each
	// operation.
	statements [][]syntax.Statement
	// marker holds the marker of each operation, or 0 for an operation
	// without one, and byMarker the operation of each marker.
	marker   []int64
	byMarker map[int64]int
	// committed holds the LSNs of the commits of the marker of each
	// operation, and commitOp the operation of each commit with a marker.
	committed map[int][]logentry.LSN
	commitOp  map[logentry.LSN]int
	// lsns are the LSNs of the commits, in order, and leaderTime holds the
	// leader time of each.
	lsns       []logentry.LSN
	leaderTime map[logentry.LSN]time.Time
	// group holds the group of the idempotency key of each operation, or -1
	// for an operation without a key, and groups the groups (keycheck.go).
	group  []int
	groups []keyGroup
	// scenes holds the scenes of the keys.
	scenes     Scenes
	violations []Violation
}

func (c *txChecker) add(invariant, format string, args ...any) {
	c.violations = append(c.violations, Violation{Check: CheckNameHistory, Invariant: invariant, Message: fmt.Sprintf(format, args...)})
}

// readRequests parses the statements of each request, and finds the marker
// of each batch.
func (c *txChecker) readRequests() error {
	c.statements = make([][]syntax.Statement, len(c.ops))
	c.commitOp = map[logentry.LSN]int{}
	for i, op := range c.ops {
		if op.Request == nil {
			return fmt.Errorf("operation %d sent no request to a server", op.ID)
		}
		for j, s := range op.Request.Steps {
			p, perr := syntax.Parse(s.SQL)
			if perr != nil {
				return fmt.Errorf("statement %d of operation %d does not parse: %w", j, op.ID, perr)
			}
			if p.Params != len(s.Params) {
				return fmt.Errorf("statement %d of operation %d has %d parameters, and the request gives %d", j, op.ID, p.Params, len(s.Params))
			}
			c.statements[i] = append(c.statements[i], p.Statement)
			m, ok, err := markerOf(p.Statement, s.Params)
			if err != nil {
				return fmt.Errorf("statement %d of operation %d: %w", j, op.ID, err)
			}
			if !ok {
				continue
			}
			if c.marker[i] != 0 {
				return fmt.Errorf("operation %d inserts two markers", op.ID)
			}
			c.marker[i] = m
			if op.Request.Key != "" {
				// The sends of a key share the marker (groupKeys).
				continue
			}
			if prev, dup := c.byMarker[m]; dup {
				return fmt.Errorf("operations %d and %d have the same marker %d", c.ops[prev].ID, op.ID, m)
			}
			c.byMarker[m] = i
		}
		if op.Request.Method == MethodQuery && c.marker[i] != 0 {
			return fmt.Errorf("operation %d is a Query with a marker", op.ID)
		}
		if op.Code == codeInternal {
			c.add("", "operation %d got an error with the code INTERNAL: %s", op.ID, op.Error)
		}
	}
	return c.groupKeys()
}

// markerOf returns the marker that the statement s with the parameters
// params inserts, and false when s does not insert into markerTable.
func markerOf(s syntax.Statement, params []Value) (int64, bool, error) {
	ins, ok := s.(*syntax.Insert)
	if !ok || ins.Table.Name.Name != markerTable {
		return 0, false, nil
	}
	if len(ins.Values) != 1 || len(ins.Values[0]) != 1 {
		return 0, false, errors.New("the insert of a marker has not exactly one value")
	}
	p, ok := ins.Values[0][0].(*syntax.Param)
	if !ok || params[p.Index].Int64 == nil || *params[p.Index].Int64 <= 0 {
		return 0, false, errors.New("the insert of a marker has no parameter with a positive INT64")
	}
	return *params[p.Index].Int64, true, nil
}

// apply checks the commit cm against the batch of its marker, and applies it
// to the model.
func (c *txChecker) apply(cm Commit) error {
	e, err := logentry.DecodeEntry(cm.LSN, cm.Data)
	if err != nil {
		return fmt.Errorf("decode the committed entry at LSN %d: %w", cm.LSN, err)
	}
	c.lsns = append(c.lsns, cm.LSN)
	c.leaderTime[cm.LSN] = e.LeaderTime
	ch, err := c.model.decode(e)
	if err != nil {
		return fmt.Errorf("the committed entry at LSN %d: %w", cm.LSN, err)
	}
	c.violations = append(c.violations, entryRowViolations(cm.LSN, ch)...)
	for _, key := range ch.orphans {
		id, err := rowTable(key)
		if err != nil {
			return fmt.Errorf("the committed entry at LSN %d: %w", cm.LSN, err)
		}
		c.violations = append(c.violations, stateViolation("the committed entry at LSN %d writes the row %x of the table %d, which has no descriptor", cm.LSN, key, id))
	}
	switch markers := ch.markers(c.model); {
	case len(markers) > 1:
		c.add("TX-2", "the committed entry at LSN %d has the markers %v of %d batches, and the entry of a transaction has one", cm.LSN, markers, len(markers))
	case len(markers) == 1:
		i, ok := c.byMarker[markers[0]]
		if !ok {
			c.add("TX-2", "the committed entry at LSN %d has the marker %d, which no request of the history inserts", cm.LSN, markers[0])
			break
		}
		for _, j := range c.sends(i) {
			c.committed[j] = append(c.committed[j], cm.LSN)
		}
		c.commitOp[cm.LSN] = i
		if err := c.checkEntry(cm.LSN, i, ch); err != nil {
			return err
		}
		c.checkTenantWrites(cm.LSN, i, ch)
		if err := c.checkRecords(cm.LSN, i, ch); err != nil {
			return err
		}
	default:
		if names := ch.tableEffects(); len(names) > 0 {
			c.add("TX-2", "the committed entry at LSN %d has no marker, and changes the tables %v, which only a batch changes", cm.LSN, names)
		}
		if err := c.checkRecords(cm.LSN, -1, ch); err != nil {
			return err
		}
	}
	return c.model.apply(cm.LSN, ch)
}

// checkOutcomes checks the commits of the marker of each batch against its
// outcome. The commit of the marker of a key belongs to one of its sends, so
// a send of a key that failed can have its marker committed by another.
func (c *txChecker) checkOutcomes() {
	reported := map[int]bool{}
	for i, op := range c.ops {
		if c.marker[i] == 0 {
			continue
		}
		at, g := c.committed[i], c.group[i]
		switch {
		case len(at) > 1 && g >= 0:
			if !reported[g] {
				c.add("TX-6", "the marker %d of the key %q of the tenant %q is committed %d times, at the LSNs %v", c.marker[i], op.Request.Key, op.Request.Tenant, len(at), at)
			}
			reported[g] = true
		case len(at) > 1:
			c.add("TX-2", "the marker %d of operation %d is committed %d times, at the LSNs %v", c.marker[i], op.ID, len(at), at)
		case op.Outcome == Fail && len(at) > 0 && (g < 0 || !c.canCommit(g)):
			c.add("TX-2", "operation %d failed with %s, and its marker %d is committed at LSN %d", op.ID, describeError(op), c.marker[i], at[0])
		case op.Outcome == OK && len(at) == 0 && replayed(op):
			c.add("TX-6", "operation %d got the first response of its key %q replayed, and its marker %d is not committed", op.ID, op.Request.Key, c.marker[i])
		case op.Outcome == OK && len(at) == 0:
			c.add("TX-1", "operation %d succeeded, and its marker %d is not committed", op.ID, c.marker[i])
		}
	}
}

// describeError returns the reason or the code of the error of op, or how
// a Transaction without either ended.
func describeError(op Op) string {
	switch {
	case op.Reason != "":
		return op.Reason
	case op.Code != "":
		return "the code " + op.Code
	case op.Finish == FinishRollback:
		return "its RollbackTx"
	case op.Cut:
		return "a cut of its connection before CommitTx"
	}
	return op.Error
}

// results returns the results that the client of op got for its statements,
// in their order: of a batch or a Query that succeeded, and of a
// Transaction whatever its outcome. A replayed response holds the results
// of another send of the key, which the checks of the keys compare.
func results(op Op) []StepResult {
	if op.Response == nil || replayed(op) || op.Outcome != OK && op.Request.Method != MethodTransaction {
		return nil
	}
	return op.Response.Results
}

// checkEntry checks the entry at lsn with the changes ch against the
// statements of the batch of operation i, which run on the state before the
// entry. The entry has exactly the writes of the statements: a write that
// the entry lacks or has more is a violation of TX-2. A statement that fails
// on that state, and a write of another value, are violations of TX-3: the
// batch does not give the result of the run of the batches one at a time, in
// the commit order. checkEntry returns an error for a statement that the
// checks do not run.
func (c *txChecker) checkEntry(lsn logentry.LSN, i int, ch *entryChanges) error {
	op := c.ops[i]
	add := func(invariant, format string, args ...any) {
		c.add(invariant, "the committed entry at LSN %d of the transaction of operation %d %s", lsn, op.ID, fmt.Sprintf(format, args...))
	}
	b := newBatchRun(c.model, ch, op.Request.Tenant)
	got := c.entryResults(i)
	for j, s := range c.statements[i] {
		rows, err := b.run(s, op.Request.Steps[j].Params)
		if errors.Is(err, errNotRun) {
			return fmt.Errorf("statement %d of operation %d: %w", j, op.ID, err)
		}
		if err != nil {
			add("TX-3", "has its statement %d, which fails on the state before the entry: %v", j, err)
			return nil
		}
		if _, read := s.(*syntax.Query); read && j < len(got) {
			if seen := rowSet(got[j].Rows); !slices.Equal(seen, rows) {
				add("TX-3", "has its read %d, which returned other rows than the state before the entry has: %s", j, describeRowDiff("the read", seen, "the state", rows))
			}
		}
	}
	for _, w := range b.wrong {
		add("TX-2", "%s", w)
	}
	for name, id := range ch.names {
		s, ok := b.created[name]
		if !ok {
			add("TX-2", "changes the name of the table %s, which no statement of the batch creates", name)
			continue
		}
		if err := sameDefinition(s, ch.tables[id]); err != nil {
			add("TX-2", "creates the table %s with another definition than its statement: %v", name, err)
		}
	}
	for id := range ch.tables {
		if !slices.Contains(slices.Collect(maps.Values(ch.names)), id) {
			add("TX-2", "writes the descriptor of the object %d, which has no name of the entry", id)
		}
	}
	if ch.counter && len(b.created) == 0 {
		add("TX-2", "writes the id_counter, and no statement of the batch creates a table")
	}
	if ch.system {
		add("TX-2", "writes the catalog of a namespace, which no statement of the batch writes")
	}
	deletes := map[string]bool{}
	for _, key := range ch.deletes {
		deletes[string(key)] = true
	}
	for _, key := range slices.Sorted(maps.Keys(b.writes)) {
		w := b.writes[key]
		value, put := ch.puts[key]
		switch {
		case w.deleted && !deletes[key]:
			add("TX-2", "does not delete %s of its statements", describeKey(key))
		case !w.deleted && !put:
			add("TX-2", "does not write the row %x of its statements", key)
		case !w.deleted && !bytes.Equal(value, w.value):
			add("TX-3", "writes the row %x with the value %x, and its statements write %x on the state before the entry", key, value, w.value)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(ch.puts)) {
		if w, ok := b.writes[key]; !ok || w.deleted {
			add("TX-2", "writes the row %x, which no statement of the batch writes", key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(deletes)) {
		if w, ok := b.writes[key]; !ok || !w.deleted {
			add("TX-2", "deletes the key %x, which no statement of the batch deletes", key)
		}
	}
	for _, key := range ch.other {
		add("TX-2", "writes the key %x, which no statement of the batch writes", key)
	}
	ranges := map[rangeKey]bool{}
	for _, r := range ch.ranges {
		ranges[rangeKey{lower: string(r.Lower), upper: string(r.Upper)}] = true
	}
	want := map[rangeKey]bool{}
	for _, r := range b.ranges {
		k := rangeKey{lower: string(r.Lower), upper: string(r.Upper)}
		want[k] = true
		if !ranges[k] {
			add("TX-2", "does not delete the range [%x, %x) of its statements", r.Lower, r.Upper)
		}
	}
	for _, r := range ch.ranges {
		if !want[rangeKey{lower: string(r.Lower), upper: string(r.Upper)}] {
			add("TX-2", "deletes the range [%x, %x), which no statement of the batch deletes", r.Lower, r.Upper)
		}
	}
	return nil
}

// rangeKey is a range of keys as a key of a map.
type rangeKey struct{ lower, upper string }

// describeKey returns the key in hex in a form for a message: "the row" and
// the key for the key of a row, and "the key" and the key for another key.
func describeKey(key string) string {
	if strings.HasPrefix(key, string(keys.TableRow.Tag())) {
		return fmt.Sprintf("the row %x", key)
	}
	return fmt.Sprintf("the key %x", key)
}

// keyValue is a row that a statement writes, or why the row cannot be
// encoded.
type keyValue struct {
	key, value []byte
	err        error
}

// insertRows returns the rows that the insert s with the parameters params
// writes into t, in a batch with the tenant ID tn, or with none when tn is
// "". In a batch with a tenant ID, a row of a table with a tenant column
// whose insert leaves out the tenant column gets the tenant ID, and a row of
// another tenant fails.
func insertRows(t *catalog.Table, s *syntax.Insert, params []Value, tn string) []keyValue {
	var out []keyValue
	fill := -1
	if pos, ok := t.ColumnIndex(t.TenantColumn); ok && tn != "" && t.HasTenant() && s.Columns != nil &&
		!slices.ContainsFunc(s.Columns, func(c *syntax.Ident) bool { return c.Name == t.Columns[pos].Name }) {
		fill = pos
	}
	for _, tuple := range s.Values {
		row := make([]types.Value, len(t.Columns))
		for i := range row {
			row[i] = types.Null()
		}
		var err error
		if fill >= 0 {
			row[fill], err = tenantValue(t.Columns[fill], tn)
		}
		for k, e := range tuple {
			if err != nil {
				break
			}
			col := k
			if s.Columns != nil {
				pos, found := t.ColumnIndexByName(s.Columns[k].Name)
				if !found {
					err = fmt.Errorf("the table has no column %s", s.Columns[k].Name)
					break
				}
				col = pos
			}
			p, ok := e.(*syntax.Param)
			if !ok {
				err = fmt.Errorf("%w: a value of an insert that is not a parameter", errNotRun)
				break
			}
			if row[col], err = params[p.Index].typed(); err != nil {
				break
			}
		}
		if err == nil && tn != "" && !rowTenantIs(t, row, tn) {
			err = fmt.Errorf("a row of the table %d has another tenant than the batch", t.ID)
		}
		if err != nil {
			out = append(out, keyValue{err: err})
			continue
		}
		key, value, err := access.Table{Def: t}.EncodeRow(row)
		out = append(out, keyValue{key: key, value: value, err: err})
	}
	return out
}

// tenantValue returns the value of the tenant column c whose tenant ID is
// tn.
func tenantValue(c catalog.Column, tn string) (types.Value, error) {
	id, err := tenant.Parse(tn, "the tenant ID of a batch")
	if err != nil {
		return types.Value{}, err
	}
	v, ok := id.Value(c.Type.Kind())
	if !ok {
		return types.Value{}, fmt.Errorf("no value of the tenant column %s has the tenant ID of the batch", c.Name)
	}
	return v, nil
}

// sameDefinition returns an error when the table t does not have the columns,
// the primary key, and the tenant column of the statement s.
func sameDefinition(s *syntax.CreateTable, t *catalog.Table) error {
	if t == nil {
		return errors.New("the entry has no descriptor of the table")
	}
	if len(t.Columns) != len(s.Columns) {
		return fmt.Errorf("the descriptor has %d columns, and the statement %d", len(t.Columns), len(s.Columns))
	}
	for i, col := range s.Columns {
		typ, err := typeOf(col.Type)
		if err != nil {
			return err
		}
		if got := t.Columns[i]; got.Name != col.Name.Name || !got.Type.Equal(typ) {
			return fmt.Errorf("column %d is %s %s in the descriptor, and %s %s in the statement", i, got.Name, got.Type, col.Name.Name, typ)
		}
	}
	var pk []string
	for _, cs := range s.Constraints {
		if cs.Kind == syntax.ConstraintPrimaryKey {
			for _, col := range cs.Columns {
				pk = append(pk, col.Name)
			}
		}
	}
	var got []string
	for _, id := range t.PrimaryKey.Columns {
		i, ok := t.ColumnIndex(id)
		if !ok {
			return fmt.Errorf("the primary key has the column ID %d, which the table does not have", id)
		}
		got = append(got, t.Columns[i].Name)
	}
	if !slices.Equal(got, pk) {
		return fmt.Errorf("the primary key is %v in the descriptor, and %v in the statement", got, pk)
	}
	var tenantBy, gotTenant string
	if s.TenantBy != nil {
		tenantBy = s.TenantBy.Name
	}
	if t.HasTenant() {
		i, ok := t.ColumnIndex(t.TenantColumn)
		if !ok {
			return fmt.Errorf("the tenant column has the column ID %d, which the table does not have", t.TenantColumn)
		}
		gotTenant = t.Columns[i].Name
	}
	if gotTenant != tenantBy {
		return fmt.Errorf("the tenant column is %q in the descriptor, and %q in the statement", gotTenant, tenantBy)
	}
	return nil
}

// typeOf returns the type that a column of the type typ has.
func typeOf(typ *syntax.Type) (types.Type, error) {
	nullable := typ.Kind == syntax.TypeNullable
	if nullable {
		typ = typ.Elem
	}
	kinds := map[syntax.TypeKind]types.Kind{syntax.TypeInt64: types.Int64, syntax.TypeString: types.String, syntax.TypeBool: types.Bool}
	k, ok := kinds[typ.Kind]
	if !ok {
		return types.Type{}, fmt.Errorf("the type of kind %d, which the check does not know", typ.Kind)
	}
	if nullable {
		return types.NullableOf(types.Of(k))
	}
	return types.Of(k), nil
}

// observation is what one read saw: the rows of a table for which a
// condition holds, or that the table does not exist.
type observation struct {
	table string
	// tenant is the tenant ID of the read, or "" for none. A read with a
	// tenant ID sees only the rows of the tenant of a table with a tenant
	// column.
	tenant string
	// where is the condition of the read, or nil, and params are the
	// parameters of its statement.
	where  syntax.Expr
	params []Value
	exists bool
	rows   []string
}

// observations returns what the reads of operation i saw. A replayed
// response holds what the reads of another send of the key saw, which the
// checks of the keys compare.
func (c *txChecker) observations(i int) ([]observation, error) {
	op := c.ops[i]
	if replayed(op) {
		return nil, nil
	}
	var out []observation
	for j, s := range c.statements[i] {
		q, ok := s.(*syntax.Query)
		if !ok {
			continue
		}
		name, where, err := readOf(q)
		if err != nil {
			return nil, fmt.Errorf("statement %d of operation %d: %w", j, op.ID, err)
		}
		o := observation{table: name, tenant: op.Request.Tenant, where: where, params: op.Request.Steps[j].Params}
		res := results(op)
		switch {
		case op.Outcome == OK && len(res) != len(c.statements[i]):
			return nil, fmt.Errorf("operation %d succeeded with no result for each of its %d statements", op.ID, len(c.statements[i]))
		case j < len(res):
			o.exists, o.rows = true, rowSet(res[j].Rows)
			out = append(out, o)
		case op.Request.Method == MethodQuery && op.Outcome == Fail && op.Reason == reasons.ObjectNotFound.Reason():
			out = append(out, o)
		}
	}
	return out, nil
}

// checkReads checks each read against the states of the commits.
func (c *txChecker) checkReads() error {
	done := c.done()
	for i, op := range c.ops {
		obs, err := c.observations(i)
		if err != nil {
			return err
		}
		if len(obs) == 0 {
			continue
		}
		lower, upper, last := c.window(i, done)
		found, err := c.matchIn(obs, lower, upper)
		if err != nil {
			return fmt.Errorf("operation %d: %w", op.ID, err)
		}
		if found {
			continue
		}
		invariant := "TX-4"
		if last >= 0 && c.ops[last].Request.Life < op.Request.Life {
			invariant = "TX-1"
		}
		seen, ok, err := c.matchBefore(obs, lower)
		if err != nil {
			return fmt.Errorf("operation %d: %w", op.ID, err)
		}
		if ok {
			c.add(invariant, "the reads of operation %d see the state at LSN %d, and operation %d succeeded before operation %d started, with its commit at LSN %d", op.ID, seen, c.ops[last].ID, op.ID, lower)
			continue
		}
		c.add(invariant, "the reads of operation %d see no committed state from LSN %d to LSN %d: %s", op.ID, lower, upper, describeObservations(obs))
	}
	return nil
}

// done returns the operations whose batch succeeded and is committed, in
// the order of their ends.
func (c *txChecker) done() []int {
	var done []int
	for i, op := range c.ops {
		if op.Outcome == OK && len(c.committed[i]) == 1 {
			done = append(done, i)
		}
	}
	sort.Slice(done, func(a, b int) bool { return c.ops[done[a]].Ended < c.ops[done[b]].Ended })
	return done
}

// window returns the LSNs of the states that operation i can read, from
// lower to upper. lower is the LSN of the latest commit of an operation of
// done that succeeded before operation i started, and last is that
// operation, or -1. done is what c.done returns.
func (c *txChecker) window(i int, done []int) (lower, upper logentry.LSN, last int) {
	last = -1
	for _, d := range done {
		if c.ops[d].Ended > c.ops[i].Invoked {
			break
		}
		if at := c.committed[d][0]; at > lower {
			lower, last = at, d
		}
	}
	return lower, max(c.upper(i), lower), last
}

// upper returns the last LSN whose state operation i can read: the LSN
// before the commit of its batch, or the last LSN of a commit whose
// operation started before operation i ended. The commit of a key is the
// commit of only one of its sends.
func (c *txChecker) upper(i int) logentry.LSN {
	if at := c.committed[i]; len(at) == 1 && (c.group[i] < 0 || c.executor(c.group[i]) == i) {
		return at[0] - 1
	}
	end := c.ops[i].Ended
	var upper logentry.LSN
	for _, lsn := range c.lsns {
		if j, ok := c.commitOp[lsn]; ok && end >= 0 && c.started(j) > end {
			continue
		}
		upper = max(upper, lsn)
	}
	return upper
}

// matchIn reports whether the observations are the state at one LSN from
// lower to upper.
func (c *txChecker) matchIn(obs []observation, lower, upper logentry.LSN) (bool, error) {
	for _, lsn := range c.model.changes(obs, lower, upper) {
		if ok, err := c.model.matches(obs, lsn); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// matchBefore returns the last LSN before lower whose state the observations
// are.
func (c *txChecker) matchBefore(obs []observation, lower logentry.LSN) (logentry.LSN, bool, error) {
	if lower == 0 {
		return 0, false, nil
	}
	lsns := c.model.changes(obs, 0, lower-1)
	for k := len(lsns) - 1; k >= 0; k-- {
		if ok, err := c.model.matches(obs, lsns[k]); ok || err != nil {
			return lsns[k], ok, err
		}
	}
	return 0, false, nil
}

// describeObservations returns the observations in a form for a message.
func describeObservations(obs []observation) string {
	var b bytes.Buffer
	for k, o := range obs {
		if k > 0 {
			b.WriteString("; ")
		}
		switch {
		case !o.exists:
			fmt.Fprintf(&b, "no table %s", o.table)
		case o.where != nil:
			fmt.Fprintf(&b, "%d rows of %s with a condition", len(o.rows), o.table)
		default:
			fmt.Fprintf(&b, "%d rows of %s", len(o.rows), o.table)
		}
	}
	return b.String()
}

// txModel is the content of the tables of the load, as the committed
// entries build it, at each LSN.
type txModel struct {
	// tables holds the definition of each table, and names the ID of the
	// table of each name of the namespace public.
	tables map[catalog.ObjectID]*catalog.Table
	names  map[string]catalog.ObjectID
	// rows holds the rows of each table, by their keys.
	rows map[catalog.ObjectID]map[string][]types.Value
	// versions holds the states of each name, in LSN order, after each
	// commit that changed it. Before its first version, a name has no
	// table.
	versions map[string][]tableVersion
}

// tableVersion is the state of a name from LSN up to the next version: the
// table of the name and its rows, or no table.
type tableVersion struct {
	lsn   logentry.LSN
	table *catalog.Table
	rows  [][]types.Value
	// all is the set of the texts of all the rows.
	all []string
}

func newTxModel() *txModel {
	return &txModel{tables: map[catalog.ObjectID]*catalog.Table{}, names: map[string]catalog.ObjectID{}, rows: map[catalog.ObjectID]map[string][]types.Value{}, versions: map[string][]tableVersion{}}
}

// entryChanges are the changes of one entry to the catalog and the rows.
type entryChanges struct {
	// names holds the tables of the names of the namespace public that the
	// entry writes, and tables the definitions of the tables that it writes.
	names  map[string]catalog.ObjectID
	tables map[catalog.ObjectID]*catalog.Table
	// counter says that the entry writes the id_counter.
	counter bool
	// puts holds the value of each row that the entry writes, by its key,
	// and rowTables the table of each such key.
	puts      map[string][]byte
	rowTables map[string]*catalog.Table
	// orphans are the keys of the rows that the entry writes into a table
	// that has no descriptor, in the order of the entry. The model has no
	// table to hold them.
	orphans [][]byte
	// deletes are the keys that the entry deletes, and other the keys of
	// any other write.
	deletes, other [][]byte
	// records holds the value of each record of an idempotency key that the
	// entry writes, by its key, and recordDeletes are the keys of the
	// records that it deletes.
	records       map[string][]byte
	recordDeletes [][]byte
	// ranges are the ranges of the keys that the entry deletes, in the
	// order of its mutations.
	ranges []logentry.TableDeleteRange
	// system says that the entry writes the catalog of the instance: the
	// namespaces.
	system bool
}

// decode returns the changes of the entry e on the state of m.
func (m *txModel) decode(e logentry.Entry) (*entryChanges, error) {
	ch := &entryChanges{names: map[string]catalog.ObjectID{}, tables: map[catalog.ObjectID]*catalog.Table{}, puts: map[string][]byte{}, rowTables: map[string]*catalog.Table{}, records: map[string][]byte{}}
	var rowPuts []logentry.TablePut
	for _, eff := range e.Mutations {
		switch eff := eff.(type) {
		case logentry.TablePut:
			switch {
			case bytes.HasPrefix(eff.Key, keys.Descriptor.Tag()):
				id, err := catalog.DecodeDescriptorKey(eff.Key)
				if err != nil {
					return nil, err
				}
				d, err := catalog.DecodeDescriptor(id, eff.Value)
				if err != nil {
					return nil, err
				}
				switch d := d.(type) {
				case *catalog.Table:
					ch.tables[id] = d
				default:
					ch.system = true
				}
			case bytes.HasPrefix(eff.Key, keys.Name.Tag()):
				ns, name, err := catalog.DecodeNameKey(eff.Key)
				if err != nil {
					return nil, err
				}
				target, err := catalog.DecodeNameTarget(eff.Value)
				if err != nil {
					return nil, err
				}
				if ns != catalog.PublicID || target.Kind != catalog.KindTable {
					ch.system = true
					continue
				}
				ch.names[name] = target.ID
			case bytes.HasPrefix(eff.Key, keys.IdCounter.Tag()):
				ch.counter = true
			case bytes.HasPrefix(eff.Key, keys.TableRow.Tag()):
				rowPuts = append(rowPuts, eff)
			case bytes.HasPrefix(eff.Key, keys.IdempotencyKey.Tag()):
				ch.records[string(eff.Key)] = eff.Value
			default:
				ch.other = append(ch.other, eff.Key)
			}
		case logentry.TableDelete:
			if bytes.HasPrefix(eff.Key, keys.IdempotencyKey.Tag()) {
				ch.recordDeletes = append(ch.recordDeletes, eff.Key)
				continue
			}
			ch.deletes = append(ch.deletes, eff.Key)
		case logentry.TableDeleteRange:
			ch.ranges = append(ch.ranges, eff)
		default:
			return nil, fmt.Errorf("a mutation of the type %T, which the load does not cause", eff)
		}
	}
	for _, p := range rowPuts {
		id, err := rowTable(p.Key)
		if err != nil {
			return nil, err
		}
		t, ok := ch.tables[id]
		if !ok {
			t, ok = m.tables[id]
		}
		if !ok {
			ch.orphans = append(ch.orphans, p.Key)
			continue
		}
		ch.puts[string(p.Key)] = p.Value
		ch.rowTables[string(p.Key)] = t
	}
	return ch, nil
}

// rowTable returns the ID of the table of the row whose key is key.
func rowTable(key []byte) (catalog.ObjectID, error) {
	id, _, _, err := keyspace.DecodeTableRowPrefix(key, false)
	if err != nil {
		return 0, fmt.Errorf("decode the key of a row: %w", err)
	}
	return catalog.ObjectID(id), nil
}

// markers returns the markers that the entry with the changes ch inserts on
// the state of m.
func (ch *entryChanges) markers(m *txModel) []int64 {
	id, ok := ch.names[markerTable]
	if !ok {
		id, ok = m.names[markerTable]
	}
	if !ok {
		return nil
	}
	var out []int64
	for key, t := range ch.rowTables {
		if t.ID != id {
			continue
		}
		row, err := access.Table{Def: t}.DecodeRow([]byte(key), ch.puts[key])
		if err != nil || len(row) != 1 || row[0].IsNull() || row[0].Kind() != types.Int64 {
			continue
		}
		out = append(out, row[0].AsInt64())
	}
	slices.Sort(out)
	return out
}

// tableEffects returns the names of the tables whose names or rows the entry
// with the changes ch writes, and "rows" for writes to rows of tables that
// have no name.
func (ch *entryChanges) tableEffects() []string {
	var out []string
	for name := range ch.names {
		out = append(out, name)
	}
	if len(ch.puts) > 0 || len(ch.orphans) > 0 || len(ch.deletes) > 0 || len(ch.ranges) > 0 {
		out = append(out, "rows")
	}
	slices.Sort(out)
	return out
}

// apply applies the changes ch of the entry at lsn to m, and adds a version
// of each name that the changes change. The ranges come first, as in the
// entry, and then the deletes: the entry holds one write for each key, and
// a write after a range stays.
func (m *txModel) apply(lsn logentry.LSN, ch *entryChanges) error {
	changed := map[string]bool{}
	// tableChanged marks the names of the table id as changed.
	tableChanged := func(id catalog.ObjectID) {
		for name, named := range m.names {
			if named == id {
				changed[name] = true
			}
		}
	}
	for _, r := range ch.ranges {
		span := keyspace.Span{Start: r.Lower, End: r.Upper}
		for id, rows := range m.rows {
			for key := range rows {
				if span.Contains([]byte(key)) {
					delete(rows, key)
					tableChanged(id)
				}
			}
		}
	}
	for _, key := range ch.deletes {
		switch {
		case bytes.HasPrefix(key, keys.TableRow.Tag()):
			id, err := rowTable(key)
			if err != nil {
				return err
			}
			delete(m.rows[id], string(key))
			tableChanged(id)
		case bytes.HasPrefix(key, keys.Name.Tag()):
			ns, name, err := catalog.DecodeNameKey(key)
			if err != nil {
				return err
			}
			if _, ok := m.names[name]; ok && ns == catalog.PublicID {
				delete(m.names, name)
				changed[name] = true
			}
		case bytes.HasPrefix(key, keys.Descriptor.Tag()):
			id, err := catalog.DecodeDescriptorKey(key)
			if err != nil {
				return err
			}
			delete(m.tables, id)
		}
	}
	for id, t := range ch.tables {
		m.tables[id] = t
	}
	for name, id := range ch.names {
		m.names[name] = id
		changed[name] = true
	}
	for key, value := range ch.puts {
		t := ch.rowTables[key]
		if m.rows[t.ID] == nil {
			m.rows[t.ID] = map[string][]types.Value{}
		}
		// The model keeps a NULL in a column that does not allow NULL, and
		// has no row at a key whose value does not decode: the check of TX-5
		// reports both.
		if row, err := (access.Table{Def: nullable(t)}).DecodeRow([]byte(key), value); err == nil {
			m.rows[t.ID][key] = row
		} else {
			delete(m.rows[t.ID], key)
		}
		tableChanged(t.ID)
	}
	for name := range changed {
		id, ok := m.names[name]
		if !ok {
			m.versions[name] = append(m.versions[name], tableVersion{lsn: lsn})
			continue
		}
		rows := slices.Collect(maps.Values(m.rows[id]))
		all, err := typedRowSet(rows)
		if err != nil {
			return fmt.Errorf("the rows of the table %s at LSN %d: %w", name, lsn, err)
		}
		m.versions[name] = append(m.versions[name], tableVersion{lsn: lsn, table: m.tables[id], rows: rows, all: all})
	}
	return nil
}

// version returns the state of the table name at lsn.
func (m *txModel) version(name string, lsn logentry.LSN) tableVersion {
	vs := m.versions[name]
	k := sort.Search(len(vs), func(k int) bool { return vs[k].lsn > lsn })
	if k == 0 {
		return tableVersion{}
	}
	return vs[k-1]
}

// changes returns the LSNs from lower to upper at which the state of a
// table of the observations can differ from the LSN before: lower, and each
// LSN after it up to upper at which a version starts.
func (m *txModel) changes(obs []observation, lower, upper logentry.LSN) []logentry.LSN {
	set := map[logentry.LSN]bool{lower: true}
	for _, o := range obs {
		for _, v := range m.versions[o.table] {
			if v.lsn > lower && v.lsn <= upper {
				set[v.lsn] = true
			}
		}
	}
	out := slices.Collect(maps.Keys(set))
	slices.Sort(out)
	return out
}

// matches reports whether each observation is the state of its table at
// lsn.
func (m *txModel) matches(obs []observation, lsn logentry.LSN) (bool, error) {
	for _, o := range obs {
		v := m.version(o.table, lsn)
		if (v.table != nil) != o.exists {
			return false, nil
		}
		if !o.exists {
			continue
		}
		want := v.all
		if o.where != nil || o.tenant != "" && v.table.HasTenant() {
			var rows [][]types.Value
			for _, row := range v.rows {
				if o.tenant != "" && !rowTenantIs(v.table, row, o.tenant) {
					continue
				}
				ok, err := holds(o.where, v.table, row, o.params)
				if errors.Is(err, errNotRun) {
					return false, err
				}
				if ok && err == nil {
					rows = append(rows, row)
				}
			}
			var err error
			if want, err = typedRowSet(rows); err != nil {
				return false, err
			}
		}
		if !slices.Equal(want, o.rows) {
			return false, nil
		}
	}
	return true, nil
}

// typedRowSet returns the rowSet of rows of the Table / State layer.
func typedRowSet(rows [][]types.Value) ([]string, error) {
	out := make([][]Value, len(rows))
	for i, row := range rows {
		out[i] = make([]Value, len(row))
		for j, v := range row {
			var err error
			if out[i][j], err = valueOf(v); err != nil {
				return nil, err
			}
		}
	}
	return rowSet(out), nil
}
