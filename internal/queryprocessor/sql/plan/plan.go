// Package plan is the stage of SQL between bind and the executor. It takes a
// bound statement, and returns its plan: the key and the range of each read,
// and what the executor does with the rows.
//
// A plan is a function of the bound statement, so it depends only on the
// text of the statement, the catalog, and the kinds of the values of the
// parameters. It holds no value of a parameter: the executor evaluates the
// ends of each range with them. So a statement reads the same key and the
// same columns of a range in every run on the same catalog, and Reads gives
// them before the statement runs.
//
// The plan of a query is a tree of nodes, and each kind of node is a type
// that implements Node. The executor runs the nodes, and Reads walks the
// same nodes: a Scan is the one place that holds the table, the key, and
// the range of a read, for both.
//
// The plan of a query takes the clauses in one order, in query. The step of
// each clause is in the file of its area:
//
//   - query.go: the order of the steps, ORDER BY, LIMIT, OFFSET, and the
//     items of the SELECT.
//   - from.go: the items of FROM, their joins, and WHERE. The file of each
//     kind of source of an item registers the function that gives its node.
//   - scan.go: the scan of a table, and the choice of its range.
//   - group.go: GROUP BY and HAVING. distinct.go: DISTINCT.
//   - union.go: UNION.
//   - node.go: the nodes that no area owns.
package plan

import (
	"cmp"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
)

// Plan is the plan of a statement: *Select, *Explain, *Insert, *Update,
// *Delete, *TruncateTable, *PurgeTenant, *CreateSchema, *DropSchema,
// *CreateTable, *DropTable, *CreateIndex, or *Nothing.
type Plan interface {
	planned()
}

// Select is the plan of a SELECT.
type Select struct {
	Subplans
	// Columns are the columns of the result.
	Columns []bind.Column
	// Root gives the rows of the result, each with one value for each
	// column.
	Root Node
}

// Subplans holds the plans of the subqueries of a statement.
type Subplans struct {
	// Subqueries holds the node of the rows of the result of each subquery
	// of the statement, at the Index of its bind.Subquery.
	Subqueries []Node
}

// subplans returns the plans of the subqueries.
func (s *Subplans) subplans() []Node { return s.Subqueries }

// Subqueries returns the node of the rows of the result of each subquery of
// the plan p, at the Index of its bind.Subquery.
func Subqueries(p Plan) []Node {
	if s, ok := p.(interface{ subplans() []Node }); ok {
		return s.subplans()
	}
	return nil
}

// nested returns the plans of the subqueries n of a statement.
func nested(n bind.Nested) Subplans {
	var s Subplans
	for _, q := range n.Subqueries {
		s.Subqueries = append(s.Subqueries, query(q.Query))
	}
	return s
}

// Insert is the plan of an INSERT. It reads the key of each row that it
// writes, and the ranges of the scans of Source.
type Insert struct {
	Subplans
	bind.Insert
	// Source is the node of the rows of the result of Query, or nil for an
	// INSERT ... VALUES.
	Source Node
}

// Update is the plan of an UPDATE: it changes each row of the scan for
// which Where holds.
type Update struct {
	Subplans
	Scan Scan
	// Where is the condition of WHERE, or nil.
	Where *bind.Expr
	// Targets holds the position of each column of SET, and Values its
	// expression.
	Targets []int
	Values  []*bind.Expr
	// Generated holds the expression of each generated column, which reads
	// the row after SET.
	Generated []bind.ColumnExpr
	bind.Returning
}

// Delete is the plan of a DELETE: it removes each row of the scan for which
// Where holds.
type Delete struct {
	Subplans
	Scan Scan
	// Where is the condition of WHERE, or nil.
	Where *bind.Expr
	bind.Returning
}

// TruncateTable is the plan of a TRUNCATE TABLE. It reads no key and no
// range.
type TruncateTable struct{ bind.TruncateTable }

// PurgeTenant is the plan of a PURGE TENANT. It reads no key and no range.
type PurgeTenant struct{ bind.PurgeTenant }

// CreateSchema is the plan of a CREATE SCHEMA.
type CreateSchema struct{ bind.CreateSchema }

// DropSchema is the plan of a DROP SCHEMA.
type DropSchema struct{ bind.DropSchema }

// CreateTable is the plan of a CREATE TABLE.
type CreateTable struct{ bind.CreateTable }

// DropTable is the plan of a DROP TABLE.
type DropTable struct{ bind.DropTable }

// CreateIndex is the plan of a CREATE INDEX.
type CreateIndex struct{ bind.CreateIndex }

// Nothing is the plan of a statement that changes nothing and returns
// nothing.
type Nothing struct{}

func (*Select) planned()        {}
func (*Insert) planned()        {}
func (*Update) planned()        {}
func (*Delete) planned()        {}
func (*TruncateTable) planned() {}
func (*PurgeTenant) planned()   {}
func (*CreateSchema) planned()  {}
func (*DropSchema) planned()    {}
func (*CreateTable) planned()   {}
func (*DropTable) planned()     {}
func (*CreateIndex) planned()   {}
func (*Nothing) planned()       {}

// Build returns the plan of the bound statement s.
func Build(s bind.Statement) Plan {
	switch s := s.(type) {
	case *bind.Select:
		return &Select{Subplans: nested(s.Nested), Columns: s.Columns, Root: query(&s.Query)}
	case *bind.Explain:
		return &Explain{Of: Build(s.Statement)}
	case *bind.Insert:
		p := &Insert{Subplans: nested(s.Nested), Insert: *s}
		if s.Query != nil {
			p.Source = query(s.Query)
		}
		return p
	case *bind.Update:
		return &Update{Subplans: nested(s.Nested), Scan: Scan{Table: s.Table, Range: chooseRange(terms(s.Where), &s.Table, Place{})}, Where: s.Where, Targets: s.Targets, Values: s.Values, Generated: s.Generated, Returning: s.Returning}
	case *bind.Delete:
		return &Delete{Subplans: nested(s.Nested), Scan: Scan{Table: s.Table, Range: chooseRange(terms(s.Where), &s.Table, Place{})}, Where: s.Where, Returning: s.Returning}
	case *bind.TruncateTable:
		return &TruncateTable{*s}
	case *bind.PurgeTenant:
		return &PurgeTenant{*s}
	case *bind.CreateSchema:
		return &CreateSchema{*s}
	case *bind.DropSchema:
		return &DropSchema{*s}
	case *bind.CreateTable:
		return &CreateTable{*s}
	case *bind.DropTable:
		return &DropTable{*s}
	case *bind.CreateIndex:
		return &CreateIndex{*s}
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
	// KeyType is the kind of the key that the read uses: PRIMARY KEY,
	// UNIQUE, INDEX, or REF, the key of a REF column.
	KeyType string
	// KeyName is the name of the unique constraint, of the index, or of the
	// REF column whose key the read uses. It is empty for the primary key.
	KeyName string
	// RangeColumns are the columns of the key, from the first, up to the
	// last column that a condition narrows. It is empty when no condition
	// narrows the range.
	RangeColumns []string
	// Path is the name by which the statement reads the table: its alias,
	// or its name. It is empty for the read of a check of a link.
	Path string
	// Check is true for the read of a check of a link, which reads the key
	// of the row that a link names, or the range of the rows that point to
	// a row that the statement removes.
	Check bool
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
// appear in the text of the statement, and then the reads of the checks of
// its links. A read of the key of a row that a statement writes, as INSERT
// does, is not a read here: the reads of an INSERT ... SELECT are those of
// its query.
func Reads(p Plan) []Read {
	scans := Scans(p)
	reads := make([]Read, len(scans))
	for i, s := range scans {
		reads[i] = s.read()
	}
	return append(reads, checkReads(p)...)
}

// Scans returns the scans of the plan p, in the order in which their tables
// appear in the text of the statement: the scans of its nodes, and of the
// nodes of its subqueries. A node that several nodes read gives its scans
// once.
func Scans(p Plan) []*Scan {
	var w walk
	switch p := p.(type) {
	case *Select:
		w.node(p.Root)
	case *Insert:
		if p.Source != nil {
			w.node(p.Source)
		}
	case *Update:
		w.scans = append(w.scans, &p.Scan)
	case *Delete:
		w.scans = append(w.scans, &p.Scan)
	}
	for _, n := range Subqueries(p) {
		w.node(n)
	}
	slices.SortStableFunc(w.scans, func(a, b *Scan) int { return cmp.Compare(a.At, b.At) })
	return w.scans
}

// walk collects the scans of the nodes of a plan.
type walk struct {
	seen  map[Node]bool
	scans []*Scan
}

// node collects the scans of the node n and of the nodes under it, unless
// the walk was at n before.
func (w *walk) node(n Node) {
	if w.seen[n] {
		return
	}
	if w.seen == nil {
		w.seen = map[Node]bool{}
	}
	w.seen[n] = true
	if s, ok := n.(*Scan); ok {
		w.scans = append(w.scans, s)
	}
	for _, in := range n.Inputs() {
		w.node(in)
	}
}
