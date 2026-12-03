package plan

import (
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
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
		for _, target := range t.Links.Targets {
			if p, ok := p.(*Update); ok && !slices.Contains(p.Targets, target.Column) {
				continue
			}
			pos, _ := target.Def.ColumnIndex(target.Def.PrimaryKey.Columns[0])
			reads = append(reads, checkRead(target.Name, "PRIMARY KEY", "", target.Def.Columns[pos].Name))
		}
	}
	if removes {
		for _, in := range t.Links.Incoming {
			col := in.Def.Columns[in.Column]
			kind, name := "REF", col.Name
			if in.Def.KeyLeads(col.ID) {
				kind, name = "PRIMARY KEY", ""
			}
			reads = append(reads, checkRead(in.Name, kind, name, col.Name))
		}
	}
	return reads
}

// checkRead returns the read of a check of a link in the table full, whose
// name has its namespace, by the key of the kind kind with the name name,
// whose range the column column narrows.
func checkRead(full, kind, name, column string) Read {
	schema, object := catalog.PublicName, full
	if i := strings.LastIndexByte(full, '.'); i >= 0 {
		schema, object = full[:i], full[i+1:]
	}
	return Read{ObjectType: "TABLE", Schema: schema, Object: object, KeyType: kind, KeyName: name, RangeColumns: []string{column}, Check: true}
}
