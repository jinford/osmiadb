package exec

import (
	"bytes"
	"errors"

	"github.com/osmiadb/osmia/internal/keyspace/keyenc"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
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
	table *catalog.Table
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
	kr := &keyRange{table: sc.table}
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

// span returns the keys from start up to end that the range holds with the
// values of its conditions. empty is true when no row can be in the range: a
// value is NULL, or the lower end is not before the upper end.
func (kr *keyRange) span() (start, end []byte, empty bool, err error) {
	pk := make([]types.Value, len(kr.equal), len(kr.equal)+1)
	for i, e := range kr.equal {
		if pk[i], err = e.eval(nil); err != nil || pk[i].IsNull() {
			return nil, nil, true, err
		}
	}
	prefix, err := kr.table.RowPrefix(pk)
	if err != nil {
		return nil, nil, true, err
	}
	start, end = prefix, keyenc.PrefixEnd(prefix)
	key := func(b bound) ([]byte, bool, error) {
		v, err := b.value.eval(nil)
		if err != nil || v.IsNull() {
			return nil, false, err
		}
		k, err := kr.table.RowPrefix(append(pk, v))
		return k, true, err
	}
	for _, b := range kr.lower {
		k, ok, err := key(b)
		if err != nil || !ok {
			return nil, nil, true, err
		}
		if b.op == syntax.OpGt {
			k = keyenc.PrefixEnd(k)
		}
		if bytes.Compare(k, start) > 0 {
			start = k
		}
	}
	for _, b := range kr.upper {
		k, ok, err := key(b)
		if err != nil || !ok {
			return nil, nil, true, err
		}
		if b.op == syntax.OpLe {
			k = keyenc.PrefixEnd(k)
		}
		if bytes.Compare(k, end) < 0 {
			end = k
		}
	}
	return start, end, bytes.Compare(start, end) >= 0, nil
}

// errStop stops a scan before its end.
var errStop = errors.New("stop the scan")

// scan reads the rows of the range kr through Scan, and calls fn with the
// key, the value, and the decoded row of each row for which where holds. fn
// does not keep key or value after it returns, and returns false to stop the
// scan. The scan passes each key through the account of the statement, also
// when where does not hold. It does not read a range that holds no row.
func (r *run) scan(kr *keyRange, where *expr, fn func(key, value []byte, row []types.Value) (bool, error)) error {
	start, end, empty, err := kr.span()
	if err != nil || empty {
		return err
	}
	err = r.tx.Scan(start, end, func(key, value []byte) error {
		row, err := kr.table.DecodeRow(key, value)
		if err != nil {
			return err
		}
		ok, err := holds(where, row)
		if err != nil {
			return err
		}
		if ok {
			more, err := fn(key, value, row)
			if err != nil {
				return err
			}
			if !more {
				return errStop
			}
		}
		return r.acct.Pass(len(key) + len(value))
	})
	if errors.Is(err, errStop) {
		return nil
	}
	return err
}
