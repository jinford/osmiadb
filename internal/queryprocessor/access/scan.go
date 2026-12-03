package access

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
)

// Range is a set of ranges of the rows of a table by the values of its
// primary key. Columns holds the conditions on the first len(Columns)
// columns of the key, in the order of the key: a row is in the set when the
// value of each of these columns meets the conditions of its column. Each
// column but the last has a condition of equality, so the set holds a range
// for each combination of the values of those columns that meet their
// conditions. A Range with no column holds every row.
type Range struct {
	Columns []Column
}

// Column holds the conditions on one column of the primary key. A value
// meets them when it is one of the values of each element of Equal, after
// each bound of Lower, and before each bound of Upper. No value of a column
// of a primary key is NULL, so NULL in Equal is the value of no row, and a
// bound of NULL holds no row.
type Column struct {
	// Equal holds the values of each condition of equality on the column.
	Equal        [][]types.Value
	Lower, Upper []Bound
}

// Bound is one end of a range on a column of the primary key. Inclusive is
// true when the value itself is in the range.
type Bound struct {
	Value     types.Value
	Inclusive bool
}

// spans returns the keys of the rows of t in r: a span for each range of r
// that can hold a row, in the order of the keys. No two spans hold one key.
// When the statement reads the rows of every tenant of t, r is no range of
// their keys, so spans returns the keys of every row of t. It counts each
// value that it takes, and each span, in the account acct, and passes each
// value through it: their number is the product of the numbers of the
// values of the columns.
//
// A value can be a value that no key holds: a DECIMAL with more digits
// after the point than the scale of its column, or with an integer part too
// large for the column. No row has such a value, and a bound of such a
// value bounds the column at the closest value that a key can hold inside
// the range, so that the spans hold the rows of r and no other row.
func (r Range) spans(t Table, acct *account.Statement) ([]keyspace.Span, error) {
	if t.EveryTenant() {
		all, err := keyspace.TableRowSpan(uint64(t.Def.ID), keyspace.AllTenants())
		return []keyspace.Span{all}, err
	}
	if n := len(t.Def.PrimaryKey.Columns); len(r.Columns) > n {
		return nil, fmt.Errorf("the ranges of the rows of the table %d have conditions on %d columns, and the primary key has %d columns", t.Def.ID, len(r.Columns), n)
	}
	// prefixes holds the values of the columns before the column i of each
	// range so far.
	prefixes := [][]types.Value{nil}
	var spans []keyspace.Span
	for i, c := range r.Columns {
		col, err := keyColumn(t.Def, i)
		if err != nil {
			return nil, err
		}
		var next [][]types.Value
		for _, pk := range prefixes {
			within, empty, err := t.bounded(pk, col.Type, c.Lower, c.Upper)
			if err != nil {
				return nil, err
			}
			switch {
			case empty:
				continue
			case len(c.Equal) == 0:
				if err := acct.Hold(len(within.Start) + len(within.End)); err != nil {
					return nil, err
				}
				spans = append(spans, within)
				continue
			}
			values, err := t.meeting(pk, col.Type, c.Equal, within, acct)
			if err != nil {
				return nil, err
			}
			for _, v := range values {
				next = append(next, append(pk[:len(pk):len(pk)], v))
			}
		}
		if len(c.Equal) == 0 {
			return sorted(spans), nil
		}
		prefixes = next
	}
	for _, pk := range prefixes {
		s, err := t.keySpan(pk)
		if err != nil {
			return nil, err
		}
		if err := acct.Hold(len(s.Start) + len(s.End)); err != nil {
			return nil, err
		}
		spans = append(spans, s)
	}
	return sorted(spans), nil
}

// sorted returns the spans, which hold no key of each other, in the order
// of the keys.
func sorted(spans []keyspace.Span) []keyspace.Span {
	slices.SortFunc(spans, func(a, b keyspace.Span) int { return bytes.Compare(a.Start, b.Start) })
	return spans
}

// meeting returns the values of the column of the type typ after the values
// pk of the columns before it that meet the conditions equal and are in
// the keys within, each once, in the order of the keys. A value is one of
// the values of each element of equal. It counts each value in acct.
func (t Table) meeting(pk []types.Value, typ types.Type, equal [][]types.Value, within keyspace.Span, acct *account.Statement) ([]types.Value, error) {
	// start returns the first key of the rows with the value v after pk,
	// or false when no row has v.
	start := func(v types.Value) ([]byte, bool, error) {
		if v.IsNull() || !keyHolds(typ, v) {
			return nil, false, nil
		}
		s, err := t.keySpan(append(pk[:len(pk):len(pk)], v))
		if err != nil {
			return nil, false, err
		}
		if err := acct.Pass(len(s.Start)); err != nil {
			return nil, false, err
		}
		return s.Start, bytes.Compare(s.Start, within.Start) >= 0 && bytes.Compare(s.End, within.End) <= 0, nil
	}
	// others holds the first keys of the values of each other condition.
	others := make([]map[string]bool, len(equal)-1)
	for j, vs := range equal[1:] {
		others[j] = map[string]bool{}
		for _, v := range vs {
			k, ok, err := start(v)
			if err != nil {
				return nil, err
			}
			if ok {
				others[j][string(k)] = true
			}
		}
	}
	type keyed struct {
		key   []byte
		value types.Value
	}
	var out []keyed
	seen := map[string]bool{}
	for _, v := range equal[0] {
		k, ok, err := start(v)
		if err != nil {
			return nil, err
		}
		if !ok || seen[string(k)] || slices.ContainsFunc(others, func(o map[string]bool) bool { return !o[string(k)] }) {
			continue
		}
		if err := acct.Hold(len(k)); err != nil {
			return nil, err
		}
		seen[string(k)] = true
		out = append(out, keyed{k, v})
	}
	slices.SortFunc(out, func(a, b keyed) int { return bytes.Compare(a.key, b.key) })
	values := make([]types.Value, len(out))
	for i, o := range out {
		values[i] = o.value
	}
	return values, nil
}

// bounded returns the keys of the rows whose first columns of the primary
// key have the values pk, and whose next column, of the type typ, is after
// each bound of lower and before each bound of upper. empty is true when
// no row can be in them: a bound is NULL, or the lower end is not before
// the upper end.
func (t Table) bounded(pk []types.Value, typ types.Type, lower, upper []Bound) (s keyspace.Span, empty bool, err error) {
	if s, err = t.keySpan(pk); err != nil {
		return keyspace.Span{}, true, err
	}
	key := func(b Bound) (keyspace.Span, error) {
		return t.keySpan(append(pk[:len(pk):len(pk)], b.Value))
	}
	for _, b := range lower {
		if b.Value.IsNull() {
			return keyspace.Span{}, true, nil
		}
		b, ok, past := keyBound(typ, b, false)
		switch {
		case past:
			return keyspace.Span{}, true, nil
		case !ok:
			continue
		}
		ks, err := key(b)
		if err != nil {
			return keyspace.Span{}, true, err
		}
		k := ks.End
		if b.Inclusive {
			k = ks.Start
		}
		if bytes.Compare(k, s.Start) > 0 {
			s.Start = k
		}
	}
	for _, b := range upper {
		if b.Value.IsNull() {
			return keyspace.Span{}, true, nil
		}
		b, ok, past := keyBound(typ, b, true)
		switch {
		case past:
			return keyspace.Span{}, true, nil
		case !ok:
			continue
		}
		ks, err := key(b)
		if err != nil {
			return keyspace.Span{}, true, err
		}
		k := ks.Start
		if b.Inclusive {
			k = ks.End
		}
		if bytes.Compare(k, s.End) < 0 {
			s.End = k
		}
	}
	return s, bytes.Compare(s.Start, s.End) >= 0, nil
}

// keyHolds reports whether a key holds the value v of a column of the type
// t: v is not a DECIMAL that does not fit t.
func keyHolds(t types.Type, v types.Value) bool {
	return t.Kind() != types.Decimal || v.AsDecimal().FitsIn(t.Precision(), t.Scale())
}

// keyBound returns the bound b on a column of the type t as a bound whose
// value a key holds, with the same values of the column in the range. upper
// is true for an upper bound. A DECIMAL with more digits after the point
// than the scale of t becomes the closest value of that scale inside the
// range, which the range then holds: no value of the column is between the
// two. ok is false when every value of the column is on the side of b that
// the range has, so that b bounds nothing, and past is true when no value
// is.
func keyBound(t types.Type, b Bound, upper bool) (out Bound, ok, past bool) {
	if keyHolds(t, b.Value) {
		return b, true, false
	}
	d := b.Value.AsDecimal()
	r := d.Round(t.Scale())
	fits := true
	// A scale of a column has a unit, so ulp is a Decimal.
	ulp, _ := decimal.FromUnscaled(0, 1, t.Scale())
	switch c := r.Compare(d); {
	case !upper && c < 0:
		r, fits = r.Add(ulp)
	case upper && c > 0:
		r, fits = r.Sub(ulp)
	}
	if v := types.DecimalValue(r); fits && keyHolds(t, v) {
		return Bound{Value: v, Inclusive: true}, true, false
	}
	// The integer part of the bound is too large for any value of the
	// column.
	positive := d.Compare(decimal.Decimal{}) > 0
	if upper {
		return Bound{}, false, !positive
	}
	return Bound{}, false, positive
}

// errRecorded stops the read of a range of a scan at its first key: the
// read only records the range.
var errRecorded = errors.New("the range is recorded")

// Scan reads the rows of t in the ranges of r through tx, and calls fn with
// each row and its size: the bytes of its key and of its value as the table
// stores them. The rows are in the order of the primary key, or, when the
// statement reads the rows of every tenant of t, of the tenant ID and then
// the primary key. When it reads the rows of every tenant, it reads every
// row of t, also the rows out of r. The row has no value to write. fn
// returns false to stop the scan. The scan still adds each range of r to
// the reads of tx: the reads of a scan are its ranges, whichever rows it
// passed. Scan stops at the first error of fn, and returns it. It reads no
// range that holds no row.
//
// The scan holds its ranges in the account acct until it ends, and passes
// each range after the first through it, as a turn of the loop over its
// ranges.
func Scan(tx Txn, acct *account.Statement, t Table, r Range, fn func(row Row, size int) (bool, error)) error {
	scope := acct.Scope()
	defer scope.Release()
	spans, err := r.spans(t, scope)
	if err != nil {
		return err
	}
	more := true
	for i, s := range spans {
		if i > 0 {
			if err := acct.Pass(len(s.Start) + len(s.End)); err != nil {
				return err
			}
		}
		if !more {
			if err := tx.Scan(s.Start, s.End, func([]byte, []byte) error { return errRecorded }); err != nil && !errors.Is(err, errRecorded) {
				return err
			}
			continue
		}
		err := tx.Scan(s.Start, s.End, func(key, value []byte) error {
			values, err := t.DecodeRow(key, value)
			if err != nil {
				return err
			}
			if more, err = fn(Row{Values: values, key: bytes.Clone(key)}, len(key)+len(value)); err == nil && !more {
				return errRecorded
			}
			return err
		})
		if err != nil && !errors.Is(err, errRecorded) {
			return err
		}
	}
	return nil
}
