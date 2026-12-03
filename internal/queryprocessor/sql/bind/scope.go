package bind

import (
	"slices"
	"strings"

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

// resolve returns the position in the scope of the column that ref reads.
// It returns OBJECT_NOT_FOUND when the scope has no such column.
func (s *scope) resolve(ref *syntax.ColumnRef) (int, error) {
	n := len(ref.Parts)
	column := ref.Parts[n-1].Name
	if s.table == nil {
		return 0, notFound("column", column)
	}
	if err := s.qualifies(ref.Parts[:n-1]); err != nil {
		return 0, err
	}
	pos, ok := s.table.ColumnIndexByName(column)
	if !ok {
		return 0, notFound("column", s.short+"."+column)
	}
	return pos, nil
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

// compileColumnRef checks the reference ref to a column of the scope sc.
func (b *binder) compileColumnRef(ref *syntax.ColumnRef, sc *scope) (*Expr, error) {
	pos, err := sc.resolve(ref)
	if err != nil {
		return nil, err
	}
	return column(pos, sc.table.Columns[pos].Type), nil
}
