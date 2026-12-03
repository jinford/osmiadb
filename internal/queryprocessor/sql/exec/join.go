package exec

import (
	"slices"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func init() { register((*run).join) }

// join runs the Join n with nested loops, in the order of its items: for
// each row of the items before an item, it runs the item again, with that
// row as its left row, and joins each row of the item for which ON is TRUE.
// A row of the items before the item of a LEFT JOIN that joins no row of
// the item joins the values of the item that have nothing.
//
// The size of a joined row is the sum of the sizes of the rows that it
// joins.
func (r *run) join(n *plan.Join, env *bind.Env, _ []types.Value, out emit) error {
	j := joining{run: r, join: n, env: env, out: out, ends: make([]int, len(n.Items))}
	width := 0
	for i, item := range n.Items {
		width += item.Input.Width()
		j.ends[i] = width
	}
	j.row = make([]types.Value, width)
	_, err := j.from(0, 0)
	return err
}

// joining is one run of a Join.
type joining struct {
	run  *run
	join *plan.Join
	env  *bind.Env
	out  emit
	// row holds the row of the items that the run joined so far: each item
	// writes its row after the rows of the items before it. So the run holds
	// one row, whatever the number of its items, and a row that it passes
	// to out is a copy.
	row []types.Value
	// ends holds, for each item, the slot after its last column in row.
	ends []int
}

// from joins the rows of the items from the index i on to the row of the
// items before i, which row holds, and whose size is size. It passes each
// joined row to out, and reports whether out takes more.
func (j *joining) from(i, size int) (bool, error) {
	if i == len(j.join.Items) {
		return j.out(slices.Clone(j.row), size)
	}
	item := j.join.Items[i]
	start, end := 0, j.ends[i]
	if i > 0 {
		start = j.ends[i-1]
	}
	more, matched := true, false
	// The item reads the row of the items before it, which does not change
	// while the item runs.
	err := j.run.rows(item.Input, j.env, j.row[:start:start], func(row []types.Value, rowSize int) (bool, error) {
		copy(j.row[start:end], row)
		ok, err := holds(item.On, j.row[:end:end], j.env)
		if err != nil || !ok {
			return err == nil, err
		}
		matched = true
		more, err = j.from(i+1, size+rowSize)
		return more, err
	})
	// more is false only after a row joined.
	if err != nil || matched || item.Kind != syntax.JoinLeft {
		return more, err
	}
	copy(j.row[start:end], item.None)
	return j.from(i+1, size)
}
