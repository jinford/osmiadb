package harness

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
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
// PURGE TENANT, INSERT ... VALUES with parameters, UPDATE and DELETE with
// WHERE, and SELECT * with WHERE and ORDER BY of columns; and in
// expressions, columns, parameters, literals, integer + and -, the
// comparisons of the types with an order, AND, OR, and NOT. A statement of a
// batch with a tenant ID sees only the rows of that tenant of a table with a
// tenant column, and an insert into such a table that leaves out the tenant
// column gives it the tenant ID.
//
// The values are values of the harness, which typemodel.go computes from
// the rules of the types. A row has a value for each column of its table, in
// the order of the columns. The checks name a row by its table and by the
// text of its key (rowKey), and not by the key that the server encodes, so a
// fault of the encoding of the keys gives other rows than the checks expect.

// errNotRun says that the checks cannot run a statement or an expression,
// because the load does not send its form. It is a defect in the harness.
var errNotRun = errors.New("the check does not run this form, which the load does not send")

// eval returns the value of the expression e on row, a row of the table t.
// params are the parameters of the statement. It fails with an error that
// wraps errNotRun for a form that the load does not send, and with another
// error when the statement fails on the row, as an integer that overflows.
func eval(e syntax.Expr, t *catalog.Table, row []Value, params []Value) (Value, error) {
	switch e := e.(type) {
	case *syntax.Param:
		if e.Index >= len(params) {
			return Value{}, fmt.Errorf("the statement has %d parameters, and no parameter %d", len(params), e.Index+1)
		}
		return paramValue(params[e.Index])
	case *syntax.ColumnRef:
		name := e.Parts[len(e.Parts)-1].Name
		i, ok := t.ColumnIndexByName(name)
		if !ok {
			return Value{}, fmt.Errorf("the table %d has no column %s", t.ID, name)
		}
		return row[i], nil
	case *syntax.Literal:
		switch e.Kind {
		case syntax.LiteralInt:
			v, err := strconv.ParseInt(e.Text, 10, 64)
			return Int64Value(v), err
		case syntax.LiteralString:
			return StringValue(e.Text), nil
		case syntax.LiteralBool:
			return BoolValue(strings.EqualFold(e.Text, "TRUE")), nil
		case syntax.LiteralNull:
			return NullValue(), nil
		case syntax.LiteralDecimal, syntax.LiteralFloat, syntax.LiteralBytes:
		}
	case *syntax.Unary:
		if e.Op == syntax.OpNot {
			v, err := eval(e.X, t, row, params)
			if err != nil || v.isNull() {
				return v, err
			}
			if v.Bool == nil {
				return Value{}, fmt.Errorf("NOT of a value of the kind %s", v.kind())
			}
			return BoolValue(!*v.Bool), nil
		}
	case *syntax.Binary:
		l, err := eval(e.L, t, row, params)
		if err != nil {
			return Value{}, err
		}
		r, err := eval(e.R, t, row, params)
		if err != nil {
			return Value{}, err
		}
		return binary(e.Op, l, r)
	case *syntax.Fold:
		v, err := eval(e.First, t, row, params)
		if err != nil {
			return Value{}, err
		}
		for _, s := range e.Steps {
			y, err := eval(s.Y, t, row, params)
			if err != nil {
				return Value{}, err
			}
			if v, err = binary(s.Op, v, y); err != nil {
				return Value{}, err
			}
		}
		return v, nil
	case *syntax.Chain:
		if e.Op != syntax.OpAnd && e.Op != syntax.OpOr {
			break
		}
		// The value that ends the chain: FALSE for AND, TRUE for OR.
		decides := e.Op == syntax.OpOr
		unknown := false
		for _, term := range e.Terms {
			v, err := eval(term, t, row, params)
			if err != nil {
				return Value{}, err
			}
			switch {
			case v.isNull():
				unknown = true
			case v.Bool == nil:
				return Value{}, fmt.Errorf("AND or OR of a value of the kind %s", v.kind())
			case *v.Bool == decides:
				return BoolValue(decides), nil
			}
		}
		if unknown {
			return NullValue(), nil
		}
		return BoolValue(!decides), nil
	}
	return Value{}, fmt.Errorf("%w: the expression %T", errNotRun, e)
}

// binary returns the value of the operator op on l and r.
func binary(op syntax.BinaryOp, l, r Value) (Value, error) {
	if l.isNull() || r.isNull() {
		return NullValue(), nil
	}
	if l.kind() != r.kind() {
		return Value{}, fmt.Errorf("the operands have the types %s and %s", l.kind(), r.kind())
	}
	switch op {
	case syntax.OpAdd, syntax.OpSub:
		if l.kind() != types.Int64 {
			break
		}
		a, b := *l.Int64, *r.Int64
		if op == syntax.OpSub {
			if b == math.MinInt64 {
				return Value{}, errors.New("the subtraction overflows INT64")
			}
			b = -b
		}
		if b > 0 && a > math.MaxInt64-b || b < 0 && a < math.MinInt64-b {
			return Value{}, errors.New("the sum overflows INT64")
		}
		return Int64Value(a + b), nil
	case syntax.OpEq, syntax.OpNe, syntax.OpLt, syntax.OpLe, syntax.OpGt, syntax.OpGe:
		c, err := compareValues(l, r)
		if err != nil {
			return Value{}, fmt.Errorf("%w: %w", errNotRun, err)
		}
		holds := map[syntax.BinaryOp]bool{
			syntax.OpEq: c == 0, syntax.OpNe: c != 0, syntax.OpLt: c < 0,
			syntax.OpLe: c <= 0, syntax.OpGt: c > 0, syntax.OpGe: c >= 0,
		}
		return BoolValue(holds[op]), nil
	case syntax.OpMul, syntax.OpDiv, syntax.OpMod, syntax.OpDistinct, syntax.OpNotDistinct, syntax.OpJSON, syntax.OpJSONText, syntax.OpIndex, syntax.OpField:
	}
	return Value{}, fmt.Errorf("%w: the operator %d on %s", errNotRun, op, l.kind())
}

// holds reports whether the condition where holds on row, a row of t. A
// nil condition holds on every row.
func holds(where syntax.Expr, t *catalog.Table, row []Value, params []Value) (bool, error) {
	if where == nil {
		return true, nil
	}
	v, err := eval(where, t, row, params)
	if err != nil {
		return false, err
	}
	return v.Bool != nil && *v.Bool, nil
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
}

func newBatchRun(m *txModel, ch *entryChanges, tn string) *batchRun {
	return &batchRun{m: m, ch: ch, tenant: tn, names: map[string]*catalog.Table{}, writes: map[rowRef]batchWrite{}, keyDeletes: map[string]bool{}, created: map[string]*syntax.CreateTable{}}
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
	v, err := eval(e, nil, nil, params)
	if err != nil {
		return "", err
	}
	if v.isNull() {
		return "", errors.New("the tenant ID of the statement is NULL")
	}
	tn, ok := tenantOf(v)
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
		for _, r := range insertRows(t, s, params, b.tenant) {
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
		t, err := b.table(s.Table.Name.Name)
		if err != nil {
			return nil, err
		}
		for _, r := range b.rows(t) {
			ok, err := holds(s.Where, t, r.row, params)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			next := slices.Clone(r.row)
			for _, a := range s.Set {
				i, found := t.ColumnIndexByName(a.Column.Name)
				if !found {
					return nil, fmt.Errorf("the table %s has no column %s", s.Table.Name.Name, a.Column.Name)
				}
				v, err := eval(a.Value, t, r.row, params)
				if err != nil {
					return nil, err
				}
				if next[i], err = storeValue(v, t.Columns[i].Type); err != nil {
					return nil, fmt.Errorf("the column %s: %w", a.Column.Name, err)
				}
			}
			key, err := rowKey(t, next)
			if err != nil {
				return nil, err
			}
			if key != r.key {
				return nil, fmt.Errorf("%w: an UPDATE of the primary key", errNotRun)
			}
			b.writes[rowRef{table: t.ID, key: key}] = batchWrite{row: next}
		}
		return nil, nil
	case *syntax.Delete:
		if s.Table == nil {
			break
		}
		t, err := b.table(s.Table.Name.Name)
		if err != nil {
			return nil, err
		}
		for _, r := range b.rows(t) {
			ok, err := holds(s.Where, t, r.row, params)
			if err != nil {
				return nil, err
			}
			if ok {
				b.writes[rowRef{table: t.ID, key: r.key}] = batchWrite{row: r.row, deleted: true}
			}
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
	t, err := b.table(spec.table)
	if err != nil {
		return nil, err
	}
	var seen [][]Value
	for _, r := range b.rows(t) {
		ok, err := holds(spec.where, t, r.row, params)
		if err != nil {
			return nil, err
		}
		if ok {
			seen = append(seen, r.row)
		}
	}
	return rowSet(seen), nil
}

// readSpec is a read of the load: SELECT * FROM <table> [WHERE <condition>]
// [ORDER BY <column>, ...].
type readSpec struct {
	table string
	// where is the condition, or nil.
	where syntax.Expr
	// order holds the columns of ORDER BY, in their order, or nil for a read
	// without ORDER BY. Each sorts in the ascending order.
	order []string
}

// readOf returns the read q of the load.
func readOf(q *syntax.Query) (readSpec, error) {
	if len(q.With) > 0 || len(q.Selects) != 1 || q.Limit != nil || q.Offset != nil {
		return readSpec{}, fmt.Errorf("%w: a query that is not SELECT * FROM <table> [WHERE <condition>] [ORDER BY <column>, ...]", errNotRun)
	}
	s := q.Selects[0]
	if s.Distinct || s.From == nil || len(s.From.Joins) > 0 || len(s.GroupBy) > 0 || s.Having != nil || len(s.Items) != 1 || !s.Items[0].Star {
		return readSpec{}, fmt.Errorf("%w: a query that is not SELECT * FROM <table> [WHERE <condition>] [ORDER BY <column>, ...]", errNotRun)
	}
	t, ok := s.From.First.(*syntax.TableName)
	if !ok {
		return readSpec{}, fmt.Errorf("%w: a query that does not read a table", errNotRun)
	}
	spec := readSpec{table: t.Name.Name.Name, where: s.Where}
	for _, o := range q.OrderBy {
		ref, ok := o.Expr.(*syntax.ColumnRef)
		if !ok || len(ref.Parts) != 1 || o.Desc {
			return readSpec{}, fmt.Errorf("%w: an item of ORDER BY that is not a column in the ascending order", errNotRun)
		}
		spec.order = append(spec.order, ref.Parts[0].Name)
	}
	return spec, nil
}
