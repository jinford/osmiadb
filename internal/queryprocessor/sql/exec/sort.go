package exec

import (
	"slices"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func init() { register((*run).sort) }

// held is a row that a statement holds to sort it: the row, the value of
// each item of ORDER BY for the row, and the size of the row.
type held struct {
	row  []types.Value
	keys []types.Value
	size int
}

// sort runs the Sort n: it holds the rows of its input, each with the value
// of each key, sorts them, and then passes each row, with its keys after it
// when n stores them. It counts each row that it holds in the working
// memory of the statement.
func (r *run) sort(n *plan.Sort, env *bind.Env, left []types.Value, out emit) error {
	var all []held
	err := r.rows(n.Input, env, left, func(row []types.Value, size int) (bool, error) {
		if err := r.acct.Hold(size); err != nil {
			return false, err
		}
		keys := make([]types.Value, len(n.Keys))
		for i, k := range n.Keys {
			v, err := k.Value.Eval(row, env)
			if err != nil {
				return false, err
			}
			keys[i] = v
		}
		all = append(all, held{row: row, keys: keys, size: size})
		return true, nil
	})
	if err != nil {
		return err
	}
	err = r.sortStable(all, func(a, b held) int {
		for i, k := range n.Keys {
			if c := compareSorted(a.keys[i], b.keys[i], k.Desc, k.NullsFirst); c != 0 {
				return c
			}
		}
		return 0
	})
	if err != nil {
		return err
	}
	for _, h := range all {
		row := h.row
		if n.Store {
			row = slices.Concat(h.row, h.keys)
		}
		more, err := out(row, h.size)
		if err != nil || !more {
			return err
		}
		if err := r.acct.Pass(0); err != nil {
			return err
		}
	}
	return nil
}

// sortStable sorts rows by cmp, and keeps the order of the rows that cmp
// finds equal. It is a merge sort, which passes each comparison through the
// account of the statement, and stops at the first failure of the account.
// It uses a second slice of the length of rows.
func (r *run) sortStable(rows []held, cmp func(a, b held) int) error {
	src, dst := rows, make([]held, len(rows))
	for width := 1; width < len(rows); width *= 2 {
		for lo := 0; lo < len(rows); lo += 2 * width {
			mid, hi := min(lo+width, len(rows)), min(lo+2*width, len(rows))
			i, j, k := lo, mid, lo
			for ; i < mid && j < hi; k++ {
				if err := r.acct.Pass(0); err != nil {
					return err
				}
				if cmp(src[j], src[i]) < 0 {
					dst[k] = src[j]
					j++
				} else {
					dst[k] = src[i]
					i++
				}
			}
			k += copy(dst[k:], src[i:mid])
			copy(dst[k:], src[j:hi])
		}
		src, dst = dst, src
	}
	copy(rows, src)
	return nil
}

// compareSorted compares a and b for ORDER BY: in the order of
// types.Compare, or its reverse when desc is true. NULL is before every
// value when nullsFirst is true, and after every value otherwise.
func compareSorted(a, b types.Value, desc, nullsFirst bool) int {
	switch {
	case a.IsNull() && b.IsNull():
		return 0
	case a.IsNull() != b.IsNull():
		if a.IsNull() == nullsFirst {
			return -1
		}
		return 1
	case desc:
		return -types.Compare(a, b)
	}
	return types.Compare(a, b)
}
