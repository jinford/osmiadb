package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
)

// distinct returns the node of the rows of the result of the SELECT part q
// after DISTINCT, from the node rows of the values of its items. It is rows
// for a part with no DISTINCT. Bind gives no query with DISTINCT.
func distinct(rows Node, _ *bind.Query) Node { return rows }
