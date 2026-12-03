package bind

import (
	"fmt"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// scope holds the columns that the expressions of a statement can read: the
// columns of the table that the statement reads, or no column.
type scope struct {
	// table is the definition of the table, or nil when the statement reads
	// no table.
	table *catalog.Table
	// short is the name of the table without its namespace. The name of a
	// column in an error follows it.
	short string
	// qualifiers are the names that refer to the table in front of the name
	// of a column: the alias of the table, or else the name of the table, and
	// the name with the namespace.
	qualifiers [][]string
}

// tableScope returns the scope of the table t. alias is the name that AS
// gives, or nil.
func tableScope(t Table, alias *syntax.Ident) *scope {
	s := &scope{table: t.Def, short: t.Object}
	if alias != nil {
		s.qualifiers = [][]string{{alias.Name}}
		return s
	}
	s.qualifiers = [][]string{{t.Object}, {t.Schema, t.Object}}
	return s
}

// resolve returns the position in the scope of the column that ref reads,
// and the names after the column: the fields that ref reads from it. The
// names in front of the column, when there are, name the table: its alias,
// or else its name, with or without its namespace. A first name that can
// begin both, the name of the table and the name of a column, fails with
// INVALID_REQUEST, as a field of the column and a column of the table could
// have the same names: resolve does not choose one. resolve returns
// OBJECT_NOT_FOUND when the scope has no such column.
func (s *scope) resolve(ref *syntax.ColumnRef) (int, []*syntax.Ident, error) {
	parts := ref.Parts
	first := parts[0]
	if s.table == nil {
		return 0, nil, notFound("column", first.Name)
	}
	pos, isColumn := s.table.ColumnIndexByName(first.Name)
	qualified := 0
	for _, q := range s.qualifiers {
		if len(q) < len(parts) && slices.EqualFunc(parts[:len(q)], q, func(p *syntax.Ident, name string) bool { return p.Name == name }) {
			if _, ok := s.table.ColumnIndexByName(parts[len(q)].Name); ok || qualified == 0 {
				qualified = len(q)
			}
		}
	}
	switch {
	case isColumn && qualified > 0:
		//msgcheck:allow the name is the name of an object, which the rule allows, and the offset is a number
		return 0, nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the name %s at the offset %d names both the table and a column; give the table another name with AS, and write that name in front of the column", first.Name, first.At))
	case isColumn:
		return pos, parts[1:], nil
	case qualified == 0:
		return 0, nil, notFound("column", s.short+"."+first.Name)
	}
	column := parts[qualified].Name
	pos, ok := s.table.ColumnIndexByName(column)
	if !ok {
		return 0, nil, notFound("column", s.short+"."+column)
	}
	return pos, parts[qualified+1:], nil
}

// qualifies returns nil when the names parts refer to the table of the
// scope in front of the name of a column, or when parts is empty. It returns
// OBJECT_NOT_FOUND otherwise.
func (s *scope) qualifies(parts []*syntax.Ident) error {
	if len(parts) == 0 {
		return nil
	}
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = p.Name
	}
	for _, q := range s.qualifiers {
		if slices.Equal(q, names) {
			return nil
		}
	}
	return notFound("table", strings.Join(names, "."))
}

// compileColumnRef checks the reference ref to a column of the scope sc,
// or to a field of the column.
func (b *binder) compileColumnRef(ref *syntax.ColumnRef, sc *scope) (*Expr, error) {
	pos, fields, err := sc.resolve(ref)
	if err != nil {
		return nil, err
	}
	x := column(pos, sc.table.Columns[pos].Type)
	if len(fields) == 0 {
		return x, nil
	}
	typ := x.typ
	steps := make([]foldStep, len(fields))
	for i, name := range fields {
		if steps[i], typ, err = fieldRule(b, typ, syntax.Step{At: name.At, Op: syntax.OpField, Name: name}, sc); err != nil {
			return nil, err
		}
	}
	return folded(typ, x, steps), nil
}
