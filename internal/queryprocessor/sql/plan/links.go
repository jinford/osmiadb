package plan

import (
	"slices"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
)

// setsKey reports whether SET of a statement that changes rows of t, with
// the columns at targets, changes their primary keys.
func setsKey(t access.Table, targets []int) bool {
	return slices.ContainsFunc(targets, func(pos int) bool {
		return slices.Contains(t.Def.PrimaryKey.Columns, t.Def.Columns[pos].ID)
	})
}

// checkReads returns the reads of the checks of the links of the plan p, a
// statement that writes a table: for each link that the statement writes,
// the read of the key of the row of its target, and, when the statement
// removes rows or changes their primary keys, for each link that points to
// the table, the read of the rows that point to a removed row. A check
// reads whatever the rows are, so the reads depend only on the statement.
func checkReads(p Plan) []Read {
	var t access.Table
	var writes, removes bool
	switch p := p.(type) {
	case *Insert:
		t, writes = p.Table.Table, true
		if c := p.OnConflict; c != nil && c.Update != nil {
			removes = setsKey(t, c.Update.Targets)
		}
	case *Update:
		t = p.Scan.Table.Table
		for _, pos := range p.Targets {
			writes = writes || t.Def.Columns[pos].IsLink()
		}
		removes = setsKey(t, p.Targets)
	case *Delete:
		t, removes = p.Scan.Table.Table, true
	default:
		return nil
	}
	if t.Links == nil {
		return nil
	}
	var reads []Read
	if writes {
		for i := range t.Links.Targets {
			target := &t.Links.Targets[i]
			if p, ok := p.(*Update); ok && !slices.Contains(p.Targets, target.Column) {
				continue
			}
			reads = append(reads, Read{ObjectType: "TABLE", ReadName: target.ReadName(), Check: true})
		}
	}
	if removes {
		for i := range t.Links.Incoming {
			reads = append(reads, Read{ObjectType: "TABLE", ReadName: t.Links.Incoming[i].ReadName(), Check: true})
		}
	}
	return reads
}
