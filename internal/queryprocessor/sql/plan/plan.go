// Package plan is the stage of SQL between bind and the executor. It takes a
// bound statement, and returns its plan: the key and the range of each read,
// and what the executor does with the rows.
//
// A plan is a function of the bound statement, so it depends only on the
// text of the statement, the catalog, and the kinds of the values of the
// parameters. It holds no value of a parameter: the executor evaluates the
// ends of each range with them. So a statement reads the same key and the
// same range in every run on the same catalog, and Reads gives them before
// the statement runs.
package plan

import (
	"strings"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
)

// Plan is the plan of a statement: *Select, *Insert, *Update, *Delete,
// *TruncateTable, *PurgeTenant, *CreateTable, *DropTable, or *Nothing.
type Plan interface {
	planned()
}

// Select is the plan of a SELECT.
type Select struct {
	// Columns are the columns of the result, and Items the expression of
	// each column.
	Columns []bind.Column
	Items   []*bind.Expr
	// Scan is the read of the table of FROM, or nil when the statement has
	// no FROM.
	Scan *Scan
	// Where is the condition of WHERE, or nil.
	Where *bind.Expr
	// Order holds the items of ORDER BY. InOrder is true when the scan
	// gives the rows in that order, so the statement does not sort them.
	Order   []bind.SortKey
	InOrder bool
	// Limit and Offset are the expressions of LIMIT and OFFSET, each nil
	// when the statement does not have it.
	Limit, Offset *bind.Expr
}

// Insert is the plan of an INSERT. It reads no range: it reads the key of
// each row that it writes.
type Insert struct{ bind.Insert }

// Update is the plan of an UPDATE: it changes each row of the scan for
// which Where holds.
type Update struct {
	Scan Scan
	// Where is the condition of WHERE, or nil.
	Where *bind.Expr
	// Targets holds the position of each column of SET, and Values its
	// expression.
	Targets []int
	Values  []*bind.Expr
}

// Delete is the plan of a DELETE: it removes each row of the scan for which
// Where holds.
type Delete struct {
	Scan Scan
	// Where is the condition of WHERE, or nil.
	Where *bind.Expr
}

// TruncateTable is the plan of a TRUNCATE TABLE. It reads no key and no
// range.
type TruncateTable struct{ bind.TruncateTable }

// PurgeTenant is the plan of a PURGE TENANT. It reads no key and no range.
type PurgeTenant struct{ bind.PurgeTenant }

// CreateTable is the plan of a CREATE TABLE.
type CreateTable struct{ bind.CreateTable }

// DropTable is the plan of a DROP TABLE.
type DropTable struct{ bind.DropTable }

// Nothing is the plan of a statement that changes nothing and returns
// nothing.
type Nothing struct{}

func (*Select) planned()        {}
func (*Insert) planned()        {}
func (*Update) planned()        {}
func (*Delete) planned()        {}
func (*TruncateTable) planned() {}
func (*PurgeTenant) planned()   {}
func (*CreateTable) planned()   {}
func (*DropTable) planned()     {}
func (*Nothing) planned()       {}

// Build returns the plan of the bound statement s.
func Build(s bind.Statement) Plan {
	switch s := s.(type) {
	case *bind.Select:
		p := &Select{Columns: s.Columns, Items: s.Items, Where: s.Where, Order: s.Order, Limit: s.Limit, Offset: s.Offset}
		if s.Table != nil {
			p.Scan = &Scan{Table: *s.Table, Range: chooseRange(s.Where, s.Table)}
			p.InOrder = inKeyOrder(s.Order, s.Table)
		}
		return p
	case *bind.Insert:
		return &Insert{*s}
	case *bind.Update:
		return &Update{Scan: Scan{Table: s.Table, Range: chooseRange(s.Where, &s.Table)}, Where: s.Where, Targets: s.Targets, Values: s.Values}
	case *bind.Delete:
		return &Delete{Scan: Scan{Table: s.Table, Range: chooseRange(s.Where, &s.Table)}, Where: s.Where}
	case *bind.TruncateTable:
		return &TruncateTable{*s}
	case *bind.PurgeTenant:
		return &PurgeTenant{*s}
	case *bind.CreateTable:
		return &CreateTable{*s}
	case *bind.DropTable:
		return &DropTable{*s}
	case *bind.Nothing:
		return &Nothing{}
	}
	panic("plan: a bound statement of an unknown kind")
}

// Read is a read of a table by a statement, as EXPLAIN shows it.
type Read struct {
	// ObjectType is TABLE.
	ObjectType string
	// Schema is the name of the namespace of the table, and Object the name
	// of the table.
	Schema, Object string
	// KeyType is the kind of the key that the read uses: PRIMARY KEY.
	KeyType string
	// KeyName is the name of the unique constraint or of the index that the
	// read uses. It is empty for the primary key.
	KeyName string
	// RangeColumns are the columns of the key, from the first, up to the
	// last column that a condition narrows. It is empty when no condition
	// narrows the range.
	RangeColumns []string
}

// String returns r in one line.
func (r Read) String() string {
	var b strings.Builder
	b.WriteString(r.ObjectType + " " + r.Schema + "." + r.Object + " " + r.KeyType)
	if r.KeyName != "" {
		b.WriteString(" " + r.KeyName)
	}
	b.WriteString(" (" + strings.Join(r.RangeColumns, ", ") + ")")
	return b.String()
}

// Reads returns the reads of the plan p, in the order in which the tables
// appear in the statement. A read of the key of a row that a statement
// writes, as INSERT does, is not a read here.
func Reads(p Plan) []Read {
	var scans []*Scan
	switch p := p.(type) {
	case *Select:
		if p.Scan != nil {
			scans = append(scans, p.Scan)
		}
	case *Update:
		scans = append(scans, &p.Scan)
	case *Delete:
		scans = append(scans, &p.Scan)
	}
	reads := make([]Read, len(scans))
	for i, s := range scans {
		reads[i] = s.read()
	}
	return reads
}
