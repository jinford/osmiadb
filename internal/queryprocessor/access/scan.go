package access

import (
	"bytes"
	"slices"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
)

// Range is a range of the rows of a table by the values of its primary key:
// the rows whose first len(Equal) columns of the primary key have the values
// of Equal, and whose next column is after each bound of Lower and before
// each bound of Upper.
type Range struct {
	Equal        []types.Value
	Lower, Upper []Bound
}

// Bound is one end of a range on a column of the primary key. Inclusive is
// true when the value itself is in the range.
type Bound struct {
	Value     types.Value
	Inclusive bool
}

// span returns the keys from start up to end of the rows of t in r. empty is
// true when no row can be in r: a value is NULL, a value of Equal is no
// value of its column, or the lower end is not before the upper end. When
// the statement reads the rows of every tenant of t, r is no range of their
// keys, so the keys are those of every row of t.
//
// A bound can be a value that no key holds: a DECIMAL with more digits
// after the point than the scale of its column, or with an integer part too
// large for the column. span then takes the closest value that a key can
// hold, so that the keys hold every row in r, and maybe some rows next to
// it. The caller checks the condition of each row.
func (r Range) span(t Table) (start, end []byte, empty bool, err error) {
	if slices.ContainsFunc(r.Equal, types.Value.IsNull) {
		return nil, nil, true, nil
	}
	if t.EveryTenant() {
		all, err := keyspace.TableRowSpan(uint64(t.Def.ID), keyspace.AllTenants())
		return all.Start, all.End, false, err
	}
	for i, v := range r.Equal {
		c, err := keyColumn(t.Def, i)
		if err != nil {
			return nil, nil, true, err
		}
		if !keyHolds(c.Type, v) {
			return nil, nil, true, nil
		}
	}
	all, err := t.keySpan(r.Equal)
	if err != nil {
		return nil, nil, true, err
	}
	start, end = all.Start, all.End
	pk := make([]types.Value, len(r.Equal), len(r.Equal)+1)
	copy(pk, r.Equal)
	// c is the column of the bounds. When the primary key has no column
	// after Equal, keySpan refuses the bounds.
	var c catalog.Column
	if len(r.Lower)+len(r.Upper) > 0 && len(r.Equal) < len(t.Def.PrimaryKey.Columns) {
		if c, err = keyColumn(t.Def, len(r.Equal)); err != nil {
			return nil, nil, true, err
		}
	}
	for _, b := range r.Lower {
		if b.Value.IsNull() {
			return nil, nil, true, nil
		}
		b, ok, past := keyBound(c.Type, b, false)
		switch {
		case past:
			return nil, nil, true, nil
		case !ok:
			continue
		}
		s, err := t.keySpan(append(pk, b.Value))
		if err != nil {
			return nil, nil, true, err
		}
		k := s.End
		if b.Inclusive {
			k = s.Start
		}
		if bytes.Compare(k, start) > 0 {
			start = k
		}
	}
	for _, b := range r.Upper {
		if b.Value.IsNull() {
			return nil, nil, true, nil
		}
		b, ok, past := keyBound(c.Type, b, true)
		switch {
		case past:
			return nil, nil, true, nil
		case !ok:
			continue
		}
		s, err := t.keySpan(append(pk, b.Value))
		if err != nil {
			return nil, nil, true, err
		}
		k := s.Start
		if b.Inclusive {
			k = s.End
		}
		if bytes.Compare(k, end) < 0 {
			end = k
		}
	}
	return start, end, bytes.Compare(start, end) >= 0, nil
}

// keyHolds reports whether a key holds the value v of a column of the type
// t: v is not a DECIMAL that does not fit t.
func keyHolds(t types.Type, v types.Value) bool {
	return t.Kind() != types.Decimal || v.AsDecimal().FitsIn(t.Precision(), t.Scale())
}

// keyBound returns the bound b on a column of the type t as a bound whose
// value a key holds. upper is true for an upper bound. A DECIMAL with more
// digits after the point than the scale of t becomes the value rounded to
// that scale, with the value in the range: the rows of the range of the
// result hold the rows of the range of b, because no value of the column is
// between the two. ok is false when every value of the column is on the
// side of b that the range has, so that b bounds nothing, and past is true
// when no value is.
func keyBound(t types.Type, b Bound, upper bool) (out Bound, ok, past bool) {
	if keyHolds(t, b.Value) {
		return b, true, false
	}
	d := b.Value.AsDecimal()
	r := types.DecimalValue(d.Round(t.Scale()))
	if keyHolds(t, r) {
		return Bound{Value: r, Inclusive: true}, true, false
	}
	// The integer part of d, rounded, is too large for any value of the
	// column.
	positive := d.Compare(decimal.Decimal{}) > 0
	if upper {
		return Bound{}, false, !positive
	}
	return Bound{}, false, positive
}

// Scan reads the rows of t in the range r through tx, and calls fn with each
// row and its size: the bytes of its key and of its value as the table
// stores them. The rows are in the order of the primary key, or, when the
// statement reads the rows of every tenant of t, of the tenant ID and then
// the primary key. When it reads the rows of every tenant, it reads every
// row of t, also the rows out of r. The row has no value to write. Scan
// stops at the first error of fn, and returns it. It does not read a range
// that holds no row.
func Scan(tx Txn, t Table, r Range, fn func(row Row, size int) error) error {
	start, end, empty, err := r.span(t)
	if err != nil || empty {
		return err
	}
	return tx.Scan(start, end, func(key, value []byte) error {
		values, err := t.DecodeRow(key, value)
		if err != nil {
			return err
		}
		return fn(Row{Values: values, key: bytes.Clone(key)}, len(key)+len(value))
	})
}
