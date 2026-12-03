package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
)

// union returns the node of the rows of the result of q before ORDER BY,
// from the node first of the rows of its first SELECT part: the rows of the
// parts that UNION joins. It is first for a query with one part. Bind gives
// no query with UNION.
func union(first Node, _ *bind.Query) Node { return first }
