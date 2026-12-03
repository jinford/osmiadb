package harness

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The checks run the statements of the load on the state that the
// committed entries build, as the server runs them, to know the writes of a
// batch and the rows of a read. They run only the forms that the load sends:
// CREATE TABLE, DROP TABLE, TRUNCATE TABLE with and without FOR TENANT,
// PURGE TENANT, INSERT ... VALUES, UPDATE and DELETE with WHERE, and SELECT
// of * or of expressions, with WHERE and ORDER BY of columns, and SELECT of
// expressions without FROM. The expressions are those of exprmodel.go. A
// statement of a batch with a tenant ID sees only the rows of that tenant of
// a table with a tenant column, and an insert into such a table that leaves
// out the tenant column gives it the tenant ID.
//
// The values are values of the harness, which typemodel.go and exprmodel.go
// compute from the rules of the types and of the expressions. A row has a
// value for each column of its table, in the order of the columns. The
// checks name a row by its table and by the text of its key (rowKey), and
// not by the key that the server encodes, so a fault of the encoding of the
// keys gives other rows than the checks expect.
//
// A statement fails on a state when the evaluation of an expression on a
// row that it needs fails, or when it writes a value that its column does
// not hold. The rules let a server leave out the rows that a range of the
// primary key, which a term of the condition gives, does not hold: the
// errors of the expressions on those rows can happen or not.

// errNotRun says that the checks cannot run a statement or an expression,
// because the load does not send its form. It is a defect in the harness.
var errNotRun = errors.New("the check does not run this form, which the load does not send")

// failError says that a statement fails on a state, with an error of one of
// the reasons of fails.
type failError struct {
	fails failures
	// what says what fails.
	what string
}

func (e *failError) Error() string { return fmt.Sprintf("%s: %s", e.what, e.fails) }

// storeError says that a place does not hold a value: NULL where its type
// allows none, and a DECIMAL with more digits than its type holds.
type storeError struct {
	fail failures
	msg  string
}

func (e *storeError) Error() string { return e.msg }

// keyTerms returns the terms of the condition where on the table t, which
// the statement names name, that give a range of the primary key: the terms
// of its top AND that compare a column of the key with a parameter or a
// literal, or that put it BETWEEN two of them.
func keyTerms(t *catalog.Table, name string, where syntax.Expr) []syntax.Expr {
	terms := []syntax.Expr{where}
	if c, ok := where.(*syntax.Chain); ok && c.Op == syntax.OpAnd {
		terms = c.Terms
	}
	constant := func(e syntax.Expr) bool {
		switch e.(type) {
		case *syntax.Param, *syntax.Literal, *syntax.TypedLiteral:
			return true
		}
		return false
	}
	isKey := func(e syntax.Expr) bool {
		ref, ok := e.(*syntax.ColumnRef)
		if !ok {
			return false
		}
		i, fields, err := resolveColumn(t, name, ref)
		return err == nil && len(fields) == 0 && slices.Contains(t.PrimaryKey.Columns, t.Columns[i].ID)
	}
	var out []syntax.Expr
	for _, term := range terms {
		switch e := term.(type) {
		case *syntax.Binary:
			if e.Op != syntax.OpDistinct && e.Op != syntax.OpNotDistinct && (isKey(e.L) && constant(e.R) || constant(e.L) && isKey(e.R)) {
				out = append(out, term)
			}
		case *syntax.Between:
			if !e.Not && isKey(e.X) && constant(e.Low) && constant(e.High) {
				out = append(out, term)
			}
		}
	}
	return out
}

// pick returns the rows of t, which the statement names name, that the
// condition where passes, in their order, and the reasons of the errors
// that the evaluation of where on the rows can end with. A nil condition
// passes each row. failed says that an evaluation that the statement needs
// fails. A row outside the range of the key that a term of where gives does
// not pass, and its errors can happen or not.
func (ev evaluator) pick(t *catalog.Table, name string, where syntax.Expr, rows []keyedRow) (pass []keyedRow, fails failures, failed bool, err error) {
	if where == nil {
		return rows, 0, false, nil
	}
	terms := keyTerms(t, name, where)
	for _, r := range rows {
		ev.row = &rowScope{t: t, name: name, row: r.row}
		inside := true
		for _, term := range terms {
			o, err := ev.eval(term, boolType)
			if err != nil {
				return nil, 0, false, err
			}
			inside = inside && o.isTrue()
		}
		o, err := ev.eval(where, boolType)
		if err != nil {
			return nil, 0, false, err
		}
		if o.t.Kind() != types.Bool && o.t.Kind() != 0 {
			return nil, 0, false, notRunForm("a condition of %s", o.t)
		}
		fails |= o.fails
		switch {
		case !inside:
		case !o.ok:
			failed = true
		case o.isTrue():
			pass = append(pass, r)
		}
	}
	return pass, fails, failed, nil
}

// rowRef names a row: its table, and the text of its key, which rowKey
// returns.
type rowRef struct {
	table catalog.ObjectID
	key   string
}

// batchWrite is the last write of a batch to one row: the row that the
// batch writes, or the row that it deletes.
type batchWrite struct {
	row     []Value
	deleted bool
}

// batchRun runs the statements of one batch on the state before its entry,
// as the server runs them: each statement reads that state and the writes of
// the statements before it. It keeps the last write of each row, the keys
// of the catalog that the statements delete, and the ranges of the keys that
// the statements delete, as the buffer of a transaction does.
type batchRun struct {
	m  *txModel
	ch *entryChanges
	// tenant is the tenant ID of the batch, or "" for none.
	tenant string
	// names holds the tables that the batch creates, by their names, with
	// the IDs and the definitions that the entry gives them, and nil for a
	// name whose table the batch drops.
	names  map[string]*catalog.Table
	writes map[rowRef]batchWrite
	// keyDeletes holds the keys of the catalog that the statements delete:
	// the names and the descriptors of the tables that they drop.
	keyDeletes map[string]bool
	// ranges are the ranges of the keys that the statements delete, in
	// order.
	ranges []logentry.TableDeleteRange
	// created holds the statements that create a table.
	created map[string]*syntax.CreateTable
	// wrong holds what the entry lacks for the statements to run.
	wrong []string
	// ids gives the values of NOW() and uuidv7() of the batch.
	ids volatile
	// fails holds the reasons of the errors that the statements that ran
	// can end with, and that the batch did not end with.
	fails failures
}

func newBatchRun(m *txModel, ch *entryChanges, tn string) *batchRun {
	return &batchRun{m: m, ch: ch, tenant: tn, names: map[string]*catalog.Table{}, writes: map[rowRef]batchWrite{}, keyDeletes: map[string]bool{}, created: map[string]*syntax.CreateTable{}, ids: anyVolatile{}}
}

// evaluator returns an evaluator of the expressions of a statement of the
// batch with the parameters params.
func (b *batchRun) evaluator(params []Value) evaluator {
	return evaluator{params: params, ids: b.ids}
}

// errNoTable says that a statement names a table that the state does not
// have.
var errNoTable = errors.New("no table has the name")

// table returns the table of the name on the state of the batch.
func (b *batchRun) table(name string) (*catalog.Table, error) {
	if t, ok := b.names[name]; ok {
		if t == nil {
			return nil, fmt.Errorf("%w %s", errNoTable, name)
		}
		return t, nil
	}
	if id, ok := b.m.names[name]; ok {
		if t := b.m.tables[id]; t != nil {
			return t, nil
		}
		return nil, fmt.Errorf("the name %s names the table %d, which has no descriptor", name, id)
	}
	return nil, fmt.Errorf("%w %s", errNoTable, name)
}

// keyedRow is a row of a table with the text of its key.
type keyedRow struct {
	key string
	row []Value
}

// rows returns the rows of t that the batch sees on its state, in the order
// of the texts of their keys: in a batch with a tenant ID, only the rows of
// the tenant of a table with a tenant column.
func (b *batchRun) rows(t *catalog.Table) []keyedRow {
	all := map[string][]Value{}
	stored := b.m.rows[t.ID]
	for _, key := range slices.Sorted(maps.Keys(stored)) {
		r := stored[key]
		if !b.removed(t.ID, key, r.key) {
			all[r.key] = r.values
		}
	}
	for ref, w := range b.writes {
		switch {
		case ref.table != t.ID:
		case w.deleted:
			delete(all, ref.key)
		default:
			all[ref.key] = w.row
		}
	}
	out := make([]keyedRow, 0, len(all))
	for key, row := range all {
		if b.tenant == "" || rowTenantIs(t, row, b.tenant) {
			out = append(out, keyedRow{key: key, row: row})
		}
	}
	slices.SortFunc(out, func(a, b keyedRow) int { return strings.Compare(a.key, b.key) })
	return out
}

// rowTenantIs reports whether the row row of t has the tenant ID tn, or
// whether t has no tenant column, so that its rows are of every tenant.
func rowTenantIs(t *catalog.Table, row []Value, tn string) bool {
	id, ok := rowTenant(t, row)
	return !ok || id == tn
}

// rowTenant returns the tenant ID of the row row of t. ok is false when t has
// no tenant column. A value of the tenant column that is no tenant ID gives
// "".
func rowTenant(t *catalog.Table, row []Value) (id string, ok bool) {
	if !t.HasTenant() {
		return "", false
	}
	pos, found := t.ColumnIndex(t.TenantColumn)
	if !found {
		return "", true
	}
	id, _ = tenantOf(row[pos])
	return id, true
}

// removed reports whether a range that a statement of the batch deleted
// holds the row of the table table at the key key of the state, whose text
// of its key is ref, and no statement wrote the row after it.
func (b *batchRun) removed(table catalog.ObjectID, key, ref string) bool {
	if _, ok := b.writes[rowRef{table: table, key: ref}]; ok {
		return false
	}
	return slices.ContainsFunc(b.ranges, func(r logentry.TableDeleteRange) bool {
		return keyspace.Span{Start: r.Lower, End: r.Upper}.Contains([]byte(key))
	})
}

// exists reports whether t has the row whose text of its key is ref on the
// state of the batch.
func (b *batchRun) exists(t *catalog.Table, ref string) bool {
	if w, ok := b.writes[rowRef{table: t.ID, key: ref}]; ok {
		return !w.deleted
	}
	key, ok := b.m.keys[t.ID][ref]
	return ok && !b.removed(t.ID, key, ref)
}

// deleteRanges deletes the ranges spans of keys, and the writes of the
// statements before it to the rows for which covers holds: the rows in the
// ranges.
func (b *batchRun) deleteRanges(spans []keyspace.Span, covers func(ref rowRef, row []Value) bool) {
	for ref, w := range b.writes {
		if covers(ref, w.row) {
			delete(b.writes, ref)
		}
	}
	for _, span := range spans {
		b.ranges = append(b.ranges, logentry.TableDeleteRange{Lower: span.Start, Upper: span.End})
	}
}

// truncateSpans returns the ranges of the keys that TRUNCATE TABLE of t
// deletes for the tenant tn, which FOR TENANT or the batch names, or for no
// tenant when tn is "": the rows of the tenant of a table with a tenant
// column, and otherwise every row, index entry, and unique entry of t. It
// leaves out the counters of the AUTO_INCREMENT columns, which a truncate
// keeps.
func truncateSpans(t *catalog.Table, tn string) ([]keyspace.Span, error) {
	if tn == "" || !t.HasTenant() {
		id := uint64(t.ID)
		return []keyspace.Span{keyspace.TableRowGroupSpan(id), keyspace.IndexEntryGroupSpan(id), keyspace.UniqueEntryGroupSpan(id)}, nil
	}
	span, err := keyspace.TableRowSpan(uint64(t.ID), keyspace.ForTenant(tn).Scope())
	if err != nil {
		return nil, err
	}
	return []keyspace.Span{span}, nil
}

// purgeSpans returns the ranges of the keys that PURGE TENANT of the tenant
// tn deletes on the state of the batch: the idempotency keys of the tenant,
// and the rows of the tenant of each table with a tenant column, in the
// order of the object IDs of the tables.
func (b *batchRun) purgeSpans(tn string) ([]keyspace.Span, error) {
	scope := keyspace.ForTenant(tn).Scope()
	idempotency, err := keyspace.IdempotencyKeySpan(scope)
	if err != nil {
		return nil, err
	}
	spans := []keyspace.Span{idempotency}
	for _, id := range slices.Sorted(maps.Keys(b.m.tables)) {
		if !b.m.tables[id].HasTenant() {
			continue
		}
		span, err := keyspace.TableRowSpan(uint64(id), scope)
		if err != nil {
			return nil, err
		}
		spans = append(spans, span)
	}
	return spans, nil
}

// statementTenant returns the tenant ID of the expression e of FOR TENANT or
// PURGE TENANT, with the parameters params, in a batch with the tenant ID
// batch, or with none when batch is "". It fails when the value is no tenant
// ID, or another tenant ID than that of the batch.
func statementTenant(e syntax.Expr, params []Value, batch string) (string, error) {
	ev := evaluator{params: params}
	o, err := ev.eval(e, types.Type{})
	if err != nil {
		return "", err
	}
	if !o.ok {
		return "", &failError{fails: o.fails, what: "the tenant ID of the statement"}
	}
	if o.v.isNull() {
		return "", errors.New("the tenant ID of the statement is NULL")
	}
	tn, ok := tenantOf(o.v)
	if !ok {
		return "", errors.New("the value of the statement is no tenant ID")
	}
	if batch != "" && tn != batch {
		return "", fmt.Errorf("the statement names the tenant %s, and the batch has the tenant %s", tn, batch)
	}
	return tn, nil
}

// run runs the statement s with the parameters params. For a read, it
// returns the rows that the read sees, as rowSet gives them. It returns an
// error when the statement fails on the state of the batch, and an error
// that wraps errNotRun for a form that the load does not send.
func (b *batchRun) run(s syntax.Statement, params []Value) ([]string, error) {
	switch s := s.(type) {
	case *syntax.Query:
		return b.read(s, params)
	case *syntax.CreateTable:
		name := s.Name.Name.Name
		if _, err := b.table(name); err == nil {
			if s.IfNotExists {
				return nil, nil
			}
			return nil, fmt.Errorf("a table has the name %s", name)
		}
		id, ok := b.ch.names[name]
		if !ok || b.ch.tables[id] == nil {
			b.wrong = append(b.wrong, fmt.Sprintf("does not create the table %s of its statement", name))
			return nil, nil
		}
		b.names[name], b.created[name] = b.ch.tables[id], s
		// A DROP TABLE before it in the batch deleted the name. The entry
		// puts the name, which the check of the created tables compares.
		delete(b.keyDeletes, string(catalog.NameKey(catalog.PublicID, name)))
		return nil, nil
	case *syntax.DropTable:
		name := s.Name.Name.Name
		t, err := b.table(name)
		if errors.Is(err, errNoTable) && s.IfExists {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if _, ok := b.created[name]; ok {
			return nil, fmt.Errorf("%w: a DROP TABLE of a table that the batch creates", errNotRun)
		}
		b.names[name] = nil
		b.keyDeletes[string(catalog.NameKey(catalog.PublicID, name))] = true
		b.keyDeletes[string(catalog.DescriptorKey(t.ID))] = true
		b.deleteRanges(access.TableSpans(t.ID), func(ref rowRef, _ []Value) bool { return ref.table == t.ID })
		return nil, nil
	case *syntax.TruncateTable:
		t, err := b.table(s.Table.Name.Name)
		if err != nil {
			return nil, err
		}
		tn := b.tenant
		if s.Tenant != nil {
			if !t.HasTenant() {
				return nil, fmt.Errorf("FOR TENANT of the table %s, which has no tenant column", s.Table.Name.Name)
			}
			if tn, err = statementTenant(s.Tenant, params, b.tenant); err != nil {
				return nil, err
			}
		}
		spans, err := truncateSpans(t, tn)
		if err != nil {
			return nil, err
		}
		b.deleteRanges(spans, func(ref rowRef, row []Value) bool {
			return ref.table == t.ID && (tn == "" || !t.HasTenant() || rowTenantIs(t, row, tn))
		})
		return nil, nil
	case *syntax.PurgeTenant:
		tn, err := statementTenant(s.Tenant, params, b.tenant)
		if err != nil {
			return nil, err
		}
		spans, err := b.purgeSpans(tn)
		if err != nil {
			return nil, err
		}
		b.deleteRanges(spans, func(ref rowRef, row []Value) bool {
			t := b.m.tables[ref.table]
			return t != nil && t.HasTenant() && rowTenantIs(t, row, tn)
		})
		return nil, nil
	case *syntax.Insert:
		t, err := b.table(s.Table.Name.Name)
		if err != nil {
			return nil, err
		}
		for _, r := range insertRows(t, s, b.evaluator(params), b.tenant) {
			b.fails |= r.fails
			if r.err != nil {
				return nil, r.err
			}
			if b.exists(t, r.key) {
				return nil, fmt.Errorf("the table %s has a row with the key %s", s.Table.Name.Name, r.key)
			}
			b.writes[rowRef{table: t.ID, key: r.key}] = batchWrite{row: r.row}
		}
		return nil, nil
	case *syntax.Update:
		name := s.Table.Name.Name
		t, err := b.table(name)
		if err != nil {
			return nil, err
		}
		ev := b.evaluator(params)
		rows, fails, failed, err := ev.pick(t, name, s.Where, b.rows(t))
		if err != nil {
			return nil, err
		}
		var next [][]Value
		for _, r := range rows {
			row := slices.Clone(r.row)
			ev.row = &rowScope{t: t, name: name, row: r.row}
			for _, a := range s.Set {
				i, found := t.ColumnIndexByName(a.Column.Name)
				if !found {
					return nil, fmt.Errorf("the table %s has no column %s", name, a.Column.Name)
				}
				o, err := ev.eval(a.Value, t.Columns[i].Type)
				if err != nil {
					return nil, err
				}
				fails |= o.fails
				if !o.ok {
					failed = true
					continue
				}
				v, err := storeValue(o.v, t.Columns[i].Type)
				if se, ok := errors.AsType[*storeError](err); ok {
					fails, failed = fails|se.fail, true
					continue
				}
				if err != nil {
					return nil, fmt.Errorf("the column %s: %w", a.Column.Name, err)
				}
				row[i] = v
			}
			next = append(next, row)
		}
		if failed {
			return nil, &failError{fails: fails, what: "the UPDATE of the table " + name}
		}
		b.fails |= fails
		for k, row := range next {
			key, err := rowKey(t, row)
			if err != nil {
				return nil, err
			}
			if key != rows[k].key {
				return nil, fmt.Errorf("%w: an UPDATE of the primary key", errNotRun)
			}
			b.writes[rowRef{table: t.ID, key: key}] = batchWrite{row: row}
		}
		return nil, nil
	case *syntax.Delete:
		if s.Table == nil {
			break
		}
		name := s.Table.Name.Name
		t, err := b.table(name)
		if err != nil {
			return nil, err
		}
		rows, fails, failed, err := b.evaluator(params).pick(t, name, s.Where, b.rows(t))
		if err != nil {
			return nil, err
		}
		if failed {
			return nil, &failError{fails: fails, what: "the DELETE of the table " + name}
		}
		b.fails |= fails
		for _, r := range rows {
			b.writes[rowRef{table: t.ID, key: r.key}] = batchWrite{row: r.row, deleted: true}
		}
		return nil, nil
	}
	return nil, fmt.Errorf("%w: the statement %T", errNotRun, s)
}

// read returns the rows that the read q with the parameters params sees on
// the state of the batch, as rowSet gives them.
func (b *batchRun) read(q *syntax.Query, params []Value) ([]string, error) {
	spec, err := readOf(q)
	if err != nil {
		return nil, err
	}
	var t *catalog.Table
	var rows []keyedRow
	if spec.table != "" {
		if t, err = b.table(spec.table); err != nil {
			return nil, err
		}
		rows = b.rows(t)
	}
	res, err := spec.run(b.evaluator(params), t, rows)
	if err != nil {
		return nil, err
	}
	if !res.ok {
		return nil, &failError{fails: res.fails, what: "the read"}
	}
	b.fails |= res.fails
	return rowSet(res.rows), nil
}

// readSpec is a read of the load: SELECT <items> [FROM <table> [AS
// <alias>]] [WHERE <condition>] [ORDER BY <column>, ...], whose items are *
// or expressions.
type readSpec struct {
	// table is the name of the table, or "" for a read without FROM, and
	// name the name by which the statement names it: its alias or its name.
	table, name string
	// where is the condition, or nil.
	where syntax.Expr
	// items are the expressions of the items, or nil for *.
	items []syntax.Expr
	// order holds the columns of ORDER BY, in their order, or nil for a read
	// without ORDER BY. Each sorts in the ascending order.
	order []string
}

// errReadForm says that a query is not a read of the load.
var errReadForm = fmt.Errorf("%w: a query that is not SELECT <items> [FROM <table> [AS <alias>]] [WHERE <condition>] [ORDER BY <column>, ...]", errNotRun)

// readOf returns the read q of the load.
func readOf(q *syntax.Query) (readSpec, error) {
	if len(q.With) > 0 || len(q.Selects) != 1 || q.Limit != nil || q.Offset != nil {
		return readSpec{}, errReadForm
	}
	s := q.Selects[0]
	if s.Distinct || s.From != nil && len(s.From.Joins) > 0 || len(s.GroupBy) > 0 || s.Having != nil {
		return readSpec{}, errReadForm
	}
	var spec readSpec
	if s.From != nil {
		t, ok := s.From.First.(*syntax.TableName)
		if !ok {
			return readSpec{}, fmt.Errorf("%w: a query that does not read a table", errNotRun)
		}
		spec.table, spec.name = t.Name.Name.Name, t.Name.Name.Name
		if t.Alias != nil {
			spec.name = t.Alias.Name
		}
	}
	spec.where = s.Where
	switch {
	case len(s.Items) == 1 && s.Items[0].Star && s.Items[0].Table == nil && s.From != nil:
	default:
		for _, it := range s.Items {
			if it.Star {
				return readSpec{}, errReadForm
			}
			spec.items = append(spec.items, it.Expr)
		}
	}
	for _, o := range q.OrderBy {
		ref, ok := o.Expr.(*syntax.ColumnRef)
		if !ok || len(ref.Parts) != 1 || o.Desc {
			return readSpec{}, fmt.Errorf("%w: an item of ORDER BY that is not a column in the ascending order", errNotRun)
		}
		spec.order = append(spec.order, ref.Parts[0].Name)
	}
	return spec, nil
}

// readResult is what a read can give on a state: its rows when ok, and an
// error with a reason of fails.
type readResult struct {
	rows  [][]Value
	ok    bool
	fails failures
}

// run returns what the read can give on the rows of the table t, which are
// in the order of their keys, with the evaluator ev: the rows that its
// condition passes, with the values of its items. A read without FROM gives
// one row.
func (spec readSpec) run(ev evaluator, t *catalog.Table, rows []keyedRow) (readResult, error) {
	pass := []keyedRow{{}}
	res := readResult{ok: true}
	if t != nil {
		var failed bool
		var err error
		if pass, res.fails, failed, err = ev.pick(t, spec.name, spec.where, rows); err != nil {
			return readResult{}, err
		}
		res.ok = !failed
	}
	for _, r := range pass {
		if spec.items == nil {
			res.rows = append(res.rows, r.row)
			continue
		}
		if t != nil {
			ev.row = &rowScope{t: t, name: spec.name, row: r.row}
		}
		out := make([]Value, len(spec.items))
		for i, e := range spec.items {
			o, err := ev.eval(e, types.Type{})
			if err != nil {
				return readResult{}, err
			}
			res.fails |= o.fails
			res.ok = res.ok && o.ok
			out[i] = resultValue(o.v)
		}
		res.rows = append(res.rows, out)
	}
	return res, nil
}

// resultValue returns v, a value of an expression that a read returns, as
// the checks compare it: a FLOAT64 of -0 is 0. The rules keep -0 out of the
// values that a column holds, and do not say whether an expression gives -0
// or 0.
func resultValue(v Value) Value {
	if v.Float64 != nil && *v.Float64 == 0 {
		return Float64Value(0)
	}
	return v
}

// resultRows returns the rows that the read spec returned, as rowSet gives
// them, with resultValue for its items.
func (spec readSpec) resultRows(rows [][]Value) []string {
	if spec.items == nil {
		return rowSet(rows)
	}
	out := make([][]Value, len(rows))
	for i, row := range rows {
		out[i] = make([]Value, len(row))
		for j, v := range row {
			out[i][j] = resultValue(v)
		}
	}
	return rowSet(out)
}
