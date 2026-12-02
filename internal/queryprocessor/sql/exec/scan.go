package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// A statement reads the rows of a table in one range of the keys of the
// primary key. The range comes from the conditions of WHERE, and the choice
// of the conditions depends only on the text of the statement and the
// definition of the table. So the range is the same in every run of the
// statement on the same table, and the record of the reads of the
// transaction, which decides its conflicts, holds that range.
//
// A condition narrows the range when it is a term of the outermost chain of
// AND of WHERE, or WHERE itself, and it compares a column of the primary key
// with an expression that reads no column: <column> <op> <expression>, or
// <expression> <op> <column>. The range takes the columns of the primary key
// from the first: each column with a condition of '=', and then the next
// column with conditions of '<', '<=', '>', or '>='. The scan still checks
// WHERE on each row in the range.

// bound is a condition on one column of the primary key: the column
// compares with the value of value by op, with the column on the left.
type bound struct {
	op    syntax.BinaryOp
	value *expr
}

// keyRange is the range of the primary key that a statement reads.
type keyRange struct {
	table access.Table
	// equal holds the conditions of '=' on the first columns of the key, one
	// for each column.
	equal []*expr
	// lower and upper hold the conditions of the range on the column after
	// them.
	lower, upper []bound
}

// flipped holds the operator that compares b with a, for each operator that
// compares a with b.
var flipped = map[syntax.BinaryOp]syntax.BinaryOp{
	syntax.OpEq: syntax.OpEq,
	syntax.OpLt: syntax.OpGt,
	syntax.OpLe: syntax.OpGe,
	syntax.OpGt: syntax.OpLt,
	syntax.OpGe: syntax.OpLe,
}

// lowerOps holds the operators of the conditions that give the lower end of
// a range. The other operators of flipped, but '=', give the upper end.
var lowerOps = map[syntax.BinaryOp]bool{syntax.OpGt: true, syntax.OpGe: true}

// chooseRange returns the range of the primary key of the table of sc that a
// statement with the condition where reads. where is nil when the statement
// has no WHERE.
func (r *run) chooseRange(where syntax.Expr, sc *scope) (*keyRange, error) {
	kr := &keyRange{table: sc.rows}
	if where == nil {
		return kr, nil
	}
	terms := []syntax.Expr{where}
	if c, ok := where.(*syntax.Chain); ok && c.Op == syntax.OpAnd {
		terms = c.Terms
	}
	// conds holds the conditions on each column of the table, by its
	// position.
	conds := map[int][]bound{}
	for _, t := range terms {
		b, ok := t.(*syntax.Binary)
		if !ok {
			continue
		}
		op, ok := flipped[b.Op]
		if !ok {
			continue
		}
		l, err := r.compile(b.L, sc)
		if err != nil {
			return nil, err
		}
		rt, err := r.compile(b.R, sc)
		if err != nil {
			return nil, err
		}
		switch {
		case l.column >= 0 && rt.constant:
			conds[l.column] = append(conds[l.column], bound{op: b.Op, value: rt})
		case rt.column >= 0 && l.constant:
			conds[rt.column] = append(conds[rt.column], bound{op: op, value: l})
		}
	}
	for _, id := range sc.table.PrimaryKey.Columns {
		pos, _ := sc.table.ColumnIndex(id)
		var equal *expr
		for _, c := range conds[pos] {
			switch {
			case c.op == syntax.OpEq:
				if equal == nil {
					equal = c.value
				}
			case lowerOps[c.op]:
				kr.lower = append(kr.lower, c)
			default:
				kr.upper = append(kr.upper, c)
			}
		}
		if equal == nil {
			break
		}
		kr.equal = append(kr.equal, equal)
		kr.lower, kr.upper = nil, nil
	}
	return kr, nil
}

// values returns the range of the primary key that kr gives with the
// values of its conditions. It evaluates the conditions in the order of the
// key, and then the lower and the upper ends. ok is false when no row can be
// in the range, because a value is NULL. The values of the conditions after
// a NULL are not evaluated.
func (kr *keyRange) values() (r access.Range, ok bool, err error) {
	r.Equal = make([]types.Value, len(kr.equal))
	for i, e := range kr.equal {
		if r.Equal[i], err = e.eval(nil); err != nil || r.Equal[i].IsNull() {
			return access.Range{}, false, err
		}
	}
	bounds := func(conds []bound, inclusive syntax.BinaryOp) ([]access.Bound, bool, error) {
		var out []access.Bound
		for _, b := range conds {
			v, err := b.value.eval(nil)
			if err != nil || v.IsNull() {
				return nil, false, err
			}
			out = append(out, access.Bound{Value: v, Inclusive: b.op == inclusive})
		}
		return out, true, nil
	}
	if r.Lower, ok, err = bounds(kr.lower, syntax.OpGe); !ok {
		return access.Range{}, false, err
	}
	if r.Upper, ok, err = bounds(kr.upper, syntax.OpLe); !ok {
		return access.Range{}, false, err
	}
	return r, true, nil
}

// errStop stops a scan before its end.
var errStop = errors.New("stop the scan")

// scan reads the rows of the range kr through Scan, and calls fn with each
// row for which where holds, and its size. fn returns false to stop the
// scan. The scan passes each row through the account of the statement, also
// when where does not hold. It does not read a range that holds no row.
func (r *run) scan(kr *keyRange, where *expr, fn func(row access.Row, size int) (bool, error)) error {
	rng, ok, err := kr.values()
	if err != nil || !ok {
		return err
	}
	err = access.Scan(r.tx, kr.table, rng, func(row access.Row, size int) error {
		ok, err := holds(where, row.Values)
		if err != nil {
			return err
		}
		if ok {
			more, err := fn(row, size)
			if err != nil {
				return err
			}
			if !more {
				return errStop
			}
		}
		return r.acct.Pass(size)
	})
	if errors.Is(err, errStop) {
		return nil
	}
	return err
}
