package access

import (
	"bytes"
	"slices"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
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
// true when no row can be in r: a value is NULL, or the lower end is not
// before the upper end. When the statement reads the rows of every tenant of
// t, r is no range of their keys, so the keys are those of every row of t.
func (r Range) span(t Table) (start, end []byte, empty bool, err error) {
	if slices.ContainsFunc(r.Equal, types.Value.IsNull) {
		return nil, nil, true, nil
	}
	if t.EveryTenant() {
		all, err := keyspace.TableRowSpan(uint64(t.Def.ID), keyspace.AllTenants())
		return all.Start, all.End, false, err
	}
	all, err := t.keySpan(r.Equal)
	if err != nil {
		return nil, nil, true, err
	}
	start, end = all.Start, all.End
	pk := make([]types.Value, len(r.Equal), len(r.Equal)+1)
	copy(pk, r.Equal)
	for _, b := range r.Lower {
		if b.Value.IsNull() {
			return nil, nil, true, nil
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
