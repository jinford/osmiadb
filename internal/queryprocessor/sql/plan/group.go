package plan

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
)

// grouped returns the node of the rows that the items of the SELECT of q
// read: the rows of rows, the rows of FROM for which WHERE holds, after
// GROUP BY and HAVING. It is rows for a query with neither. Bind gives no
// query with GROUP BY or HAVING.
func grouped(rows Node, _ *bind.Query) Node { return rows }
