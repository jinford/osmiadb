package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
)

// Distinct gives each row of Input once: a row that is equal to a row
// before it, by the equality of GROUP BY, is not given.
type Distinct struct {
	Input Node
}

// Inputs returns the input of the node.
func (n *Distinct) Inputs() []Node { return []Node{n.Input} }

// Width returns the width of the input.
func (n *Distinct) Width() int { return n.Input.Width() }

// distinct returns the node of the rows of the result of the SELECT part q
// after DISTINCT, from the node rows of the values of its items. It is rows
// for a part with no DISTINCT.
func distinct(rows Node, q *bind.Query) Node {
	if !q.Distinct {
		return rows
	}
	return &Distinct{Input: rows}
}
