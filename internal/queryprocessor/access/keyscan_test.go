package access

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// The keys of docs that a scan can read by, with the positions of their
// columns in the table, whether each is in descending order, and the
// position of the Array of a multi-valued index among them, or -1.
var docKeys = []struct {
	key   Key
	cols  []int
	desc  []bool
	array int
}{
	{Key{IndexKey, 1}, []int{1}, []bool{false}, -1},
	{Key{IndexKey, 2}, []int{2, 1}, []bool{true, false}, -1},
	{Key{IndexKey, 3}, []int{3, 2}, []bool{false, false}, 0},
	{Key{IndexKey, 4}, []int{3}, []bool{true}, 0},
	{Key{UniqueKey, 2}, []int{2, 1}, []bool{false, false}, -1},
}

// compareValues compares two values of a column of docs that are not NULL:
// two STRINGs or two INT64s.
func compareValues(a, b types.Value) int {
	if a.Kind() == types.String {
		return cmp.Compare(a.AsString(), b.AsString())
	}
	return cmp.Compare(a.AsInt64(), b.AsInt64())
}

// meetsColumn reports whether the value v of a column, or NULL, meets the
// conditions c.
func meetsColumn(v types.Value, c Column) bool {
	for _, list := range c.Equal {
		if !slices.ContainsFunc(list, func(w types.Value) bool {
			return v.IsNull() && w.IsNull() || !v.IsNull() && !w.IsNull() && compareValues(v, w) == 0
		}) {
			return false
		}
	}
	for _, b := range c.Lower {
		if v.IsNull() || compareValues(v, b.Value) < 0 || compareValues(v, b.Value) == 0 && !b.Inclusive {
			return false
		}
	}
	for _, b := range c.Upper {
		if v.IsNull() || compareValues(v, b.Value) > 0 || compareValues(v, b.Value) == 0 && !b.Inclusive {
			return false
		}
	}
	return true
}

// randomDocRange returns a range of the key of docs k from r: conditions of
// equality on the first columns, with values that no row has and with NULL
// for IS NULL, and then bounds on the next column, or none. The Array of a
// multi-valued index takes one condition of equality on its elements.
func randomDocRange(r *rand.Rand, cols []int, array int) Range {
	value := func(pos int) types.Value {
		if pos == 2 {
			return types.Int64Value(int64(r.IntN(5) - 2))
		}
		if pos == 1 && r.IntN(4) == 0 {
			return types.Null()
		}
		return types.StringValue([]string{"", "a", "b", "c", "x", "y", "z", "w"}[r.IntN(8)])
	}
	var out Range
	for i, pos := range cols {
		var c Column
		switch k := r.IntN(4); {
		case k == 0:
			return out
		case k == 1 && i != array:
			for range 1 + r.IntN(2) {
				v := value(pos)
				if v.IsNull() {
					continue
				}
				c.Lower = append(c.Lower, Bound{Value: v, Inclusive: r.IntN(2) == 0})
			}
			for range r.IntN(2) {
				if v := value(pos); !v.IsNull() {
					c.Upper = append(c.Upper, Bound{Value: v, Inclusive: r.IntN(2) == 0})
				}
			}
			out.Columns = append(out.Columns, c)
			return out
		}
		conditions := 1
		if i != array {
			conditions += r.IntN(2)
		}
		for range conditions {
			list := make([]types.Value, 1+r.IntN(3))
			for j := range list {
				list[j] = value(pos)
			}
			c.Equal = append(c.Equal, list)
		}
		if i != array && r.IntN(3) == 0 {
			if v := value(pos); !v.IsNull() {
				c.Upper = append(c.Upper, Bound{Value: v, Inclusive: true})
			}
		}
		out.Columns = append(out.Columns, c)
	}
	return out
}

// A scan by a unique constraint or an index passes each row of the tenant
// of the statement whose values meet the conditions of the range once, and
// no other row: in an ascending and in a descending column, with NULL in a
// column, for IS NULL, and for a multi-valued index, whose row meets the
// conditions on its Array when one of its elements does.
func TestAScanByAnEntryKeyPassesEachRowOfItsRangesOnce(t *testing.T) {
	for _, tenanted := range []bool{false, true} {
		r := rand.New(rand.NewPCG(seed, 11))
		tbl := docs(t, 9, tenanted)
		m := &memTxn{keys: map[string][]byte{}}
		var rows [][]types.Value
		for id := range int64(40) {
			row := docRow(r, tbl, id)
			// Two rows have one value of the unique constraint at most when
			// a value is NULL.
			if slices.ContainsFunc(rows, func(o []types.Value) bool {
				return !row[1].IsNull() && types.Equal(o[1], row[1]) && types.Equal(o[2], row[2])
			}) {
				row[1] = types.Null()
			}
			rows = append(rows, row)
			if err := Apply(m, statement(t), &tbl, "the row", Change{New: encoded(t, tbl, row)}); err != nil {
				t.Fatal(err)
			}
		}
		read := tbl
		if tenanted {
			read.Tenant = tenantID(t, "t1")
		}
		for range 400 {
			k := docKeys[r.IntN(len(docKeys))]
			rng := randomDocRange(r, k.cols, k.array)
			rng.Key = k.key
			var want []int64
			for _, row := range rows {
				if tenanted && row[4].AsString() != "t1" {
					continue
				}
				meets := true
				for i, c := range rng.Columns {
					v := row[k.cols[i]]
					if i == k.array {
						meets = meets && slices.ContainsFunc(v.Elems(), func(e types.Value) bool { return meetsColumn(e, c) })
						continue
					}
					meets = meets && meetsColumn(v, c)
				}
				if meets {
					want = append(want, row[0].AsInt64())
				}
			}
			var got []int64
			err := Scan(m, statement(t), read, rng, nil, func(row Row, _ int) (bool, error) {
				got = append(got, row.Values[0].AsInt64())
				return true, nil
			})
			slices.Sort(got)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("tenant %t: the scan by %+v of %s = %v, %v; want %v", tenanted, k.key, describeRange(rng), got, err, want)
			}
		}
	}
}

// describeRange returns the conditions of r in a form for a message.
func describeRange(r Range) string {
	out := ""
	for _, c := range r.Columns {
		out += fmt.Sprintf("[equal %v lower %v upper %v]", c.Equal, c.Lower, c.Upper)
	}
	return out
}

// A scan by a multi-valued index holds the key of each row that it passed,
// in the working memory of its statement, while its ranges can hold two
// entries of one row: a scan whose working memory is full fails with
// SIZE_LIMIT_EXCEEDED at its first row, and the same scan of one element
// holds nothing. The statement holds nothing after the scan.
func TestAScanThatCanMeetARowTwiceHoldsTheKeysOfItsRows(t *testing.T) {
	tbl := docs(t, 9, false)
	m := &memTxn{keys: map[string][]byte{}}
	row := []types.Value{types.Int64Value(1), types.StringValue("a"), types.Int64Value(0), types.ArrayValue([]types.Value{types.StringValue("x"), types.StringValue("y")})}
	if err := Apply(m, statement(t), &tbl, "the row", Change{New: encoded(t, tbl, row)}); err != nil {
		t.Fatal(err)
	}
	x, y := types.StringValue("x"), types.StringValue("y")
	for _, c := range []struct {
		name  string
		equal []types.Value
		fails bool
	}{
		{"two elements", []types.Value{x, y}, true},
		{"one element", []types.Value{x}, false},
	} {
		acct := account.NewRequest(t.Context(), tenant.ID{}, account.User).Transaction(func() error { return nil }).Statement()
		if err := acct.Hold(account.MemoryMax); err != nil {
			t.Fatal(err)
		}
		n := 0
		err := Scan(m, acct, tbl, Range{Key: Key{IndexKey, 3}, Columns: []Column{{Equal: [][]types.Value{c.equal}}}}, nil, func(Row, int) (bool, error) {
			n++
			return true, nil
		})
		e, isDB := errors.AsType[*dberr.Error](err)
		switch {
		case c.fails && (!isDB || e.Reason() != reasons.SizeLimitExceeded || n != 0):
			t.Errorf("the scan of %s with a full working memory = %v after %d rows, want SIZE_LIMIT_EXCEEDED before the first", c.name, err, n)
		case !c.fails && (err != nil || n != 1):
			t.Errorf("the scan of %s with a full working memory = %v after %d rows, want 1 row", c.name, err, n)
		}
		if got := acct.Memory(); got != account.MemoryMax {
			t.Errorf("after the scan of %s, the statement holds %d bytes, want %d", c.name, got, account.MemoryMax)
		}
	}
}

// A scan fails when an entry in its ranges has no row, and when it reads
// by a key that the table does not have, or by a key other than the
// primary key while it reads the rows of every tenant.
func TestAScanOfABrokenKeyFails(t *testing.T) {
	tbl := docs(t, 9, false)
	m := &memTxn{keys: map[string][]byte{}}
	row := []types.Value{types.Int64Value(1), types.StringValue("a"), types.Int64Value(0), types.ArrayValue(nil)}
	if err := Apply(m, statement(t), &tbl, "the row", Change{New: encoded(t, tbl, row)}); err != nil {
		t.Fatal(err)
	}
	pass := func(Row, int) (bool, error) { return true, nil }
	bySA := Range{Key: Key{IndexKey, 1}, Columns: []Column{{Equal: [][]types.Value{{types.StringValue("a")}}}}}
	if err := Scan(m, statement(t), tbl, bySA, nil, pass); err != nil {
		t.Fatalf("the scan by the index of a row = %v, want nil", err)
	}
	for name, r := range map[string]Range{
		"an index that the table does not have":            {Key: Key{IndexKey, 9}},
		"a unique constraint that the table does not have": {Key: Key{UniqueKey, 1}},
	} {
		if err := Scan(m, statement(t), tbl, r, nil, pass); err == nil {
			t.Errorf("the scan by %s = nil, want an error", name)
		}
	}
	every := docs(t, 9, true)
	if err := Scan(m, statement(t), every, Range{Key: Key{IndexKey, 1}}, nil, pass); err == nil {
		t.Errorf("the scan of every tenant by an index = nil, want an error")
	}
	key, err := tbl.RowKey([]types.Value{types.Int64Value(1)})
	if err != nil {
		t.Fatal(err)
	}
	m.Delete(key)
	if err := Scan(m, statement(t), tbl, bySA, nil, pass); err == nil {
		t.Errorf("the scan of an entry without its row = nil, want an error")
	}
}
