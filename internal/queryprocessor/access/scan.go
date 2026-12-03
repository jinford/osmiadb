package access

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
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

// ranges calls fn with the keys of each range of r that can hold a row, in
// the order of the keys. No two ranges hold one key. When the statement
// reads the rows of every tenant of t, r is no range of their keys, so
// ranges gives the keys of every row of t. It stops at the first error of
// fn, and returns it.
//
// The values of each column of the key that meet the conditions of the
// column do not depend on the columns before it, so ranges takes them once
// for each column, and makes the ranges one by one, as the product of the
// values of the columns. It passes each value through the account acct.
//
// A value can be a value that no key holds: a DECIMAL with more digits
// after the point than the scale of its column, or with an integer part too
// large for the column. No row has such a value, and a bound of such a
// value bounds the column at the closest value that a key can hold inside
// the range, so that the ranges hold the rows of r and no other row.
func (r Range) ranges(t Table, acct *account.Statement, fn func(keyspace.Span) error) error {
	if t.EveryTenant() {
		all, err := keyspace.TableRowSpan(uint64(t.Def.ID), keyspace.AllTenants())
		if err != nil {
			return err
		}
		return fn(all)
	}
	if n := len(t.Def.PrimaryKey.Columns); len(r.Columns) > n {
		return fmt.Errorf("the ranges of the rows of the table %d have conditions on %d columns, and the primary key has %d columns", t.Def.ID, len(r.Columns), n)
	}
	// lists holds the values of each column with a condition of equality,
	// and bounds is the column after them with bounds alone, or -1. first
	// holds the first value of each list: the values of the columns before
	// a column, for its keys.
	var lists [][]types.Value
	var first []types.Value
	bounds := -1
	for i, c := range r.Columns {
		if len(c.Equal) == 0 {
			bounds = i
			break
		}
		col, err := keyColumn(t.Def, i)
		if err != nil {
			return err
		}
		within, empty, err := t.bounded(first, col.Type, c.Lower, c.Upper)
		if err != nil || empty {
			return err
		}
		values, err := t.meeting(first, col.Type, c.Equal, within, acct)
		if err != nil || len(values) == 0 {
			return err
		}
		lists = append(lists, values)
		first = append(first, values[0])
	}
	// at holds the position of the value of each column in its list, for
	// the range that comes next.
	at := make([]int, len(lists))
	pk := make([]types.Value, len(lists))
	for {
		for i, vs := range lists {
			pk[i] = vs[at[i]]
		}
		s, err := t.keySpan(pk)
		empty := false
		if err == nil && bounds >= 0 {
			c := r.Columns[bounds]
			var col catalog.Column
			if col, err = keyColumn(t.Def, bounds); err == nil {
				s, empty, err = t.bounded(pk, col.Type, c.Lower, c.Upper)
			}
		}
		if err != nil {
			return err
		}
		if !empty {
			if err := fn(s); err != nil {
				return err
			}
		}
		i := len(at) - 1
		for ; i >= 0; i-- {
			if at[i]++; at[i] < len(lists[i]) {
				break
			}
			at[i] = 0
		}
		if i < 0 {
			return nil
		}
	}
}

// meeting returns the values of the column of the type typ after the values
// pk of the columns before it that meet the conditions equal and are in
// the keys within, each once, in the order of the keys. A value is one of
// the values of each element of equal. It passes each value through acct.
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
// The scan passes each range after the first through the account acct, as
// a turn of the loop over its ranges.
func Scan(tx Txn, acct *account.Statement, t Table, r Range, fn func(row Row, size int) (bool, error)) error {
	more, n := true, 0
	return r.ranges(t, acct, func(s keyspace.Span) error {
		if n++; n > 1 {
			if err := acct.Pass(len(s.Start) + len(s.End)); err != nil {
				return err
			}
		}
		if !more {
			if err := tx.Scan(s.Start, s.End, func([]byte, []byte) error { return errRecorded }); !errors.Is(err, errRecorded) {
				return err
			}
			return nil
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
		if errors.Is(err, errRecorded) {
			return nil
		}
		return err
	})
}
