package bind

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// bindSelect binds SELECT <items> [FROM <table> [AS <alias>]] [WHERE
// <condition>] [ORDER BY <expression> [ASC | DESC], ...] [LIMIT <n>]
// [OFFSET <n>].
func (b *binder) bindSelect(q *syntax.Query) (Statement, error) {
	switch {
	case len(q.With) > 0:
		return nil, notBuilt("this server does not run WITH")
	case len(q.Selects) != 1:
		return nil, notBuilt("this server does not run UNION")
	}
	s := q.Selects[0]
	switch {
	case s.Distinct:
		return nil, notBuilt("this server does not run DISTINCT")
	case len(s.GroupBy) > 0 || s.Having != nil:
		return nil, notBuilt("this server does not run GROUP BY and HAVING")
	case s.From != nil && len(s.From.Joins) > 0:
		return nil, notBuilt("this server does not run JOIN")
	}
	if q.Offset != nil && len(q.OrderBy) == 0 {
		return nil, dberr.New(reasons.InvalidRequest, "OFFSET needs ORDER BY: without an order, the rows that OFFSET skips are not defined")
	}
	out := &Select{}
	sc := &scope{}
	if s.From != nil {
		from, ok := s.From.First.(*syntax.TableName)
		if !ok {
			return nil, notBuilt("this server does not run the functions in FROM")
		}
		t, err := b.useTable(from.Name)
		if err != nil {
			return nil, err
		}
		out.Table = &t
		sc = tableScope(t, from.Alias)
	}
	var err error
	if out.Columns, out.Items, err = b.selectItems(s.Items, sc); err != nil {
		return nil, err
	}
	if s.Where != nil {
		if out.Where, err = b.condition(s.Where, sc); err != nil {
			return nil, err
		}
	}
	if out.Order, err = b.orderBy(q.OrderBy, s.Items, out.Items, sc); err != nil {
		return nil, err
	}
	if out.Limit, err = b.count(q.Limit, "LIMIT"); err != nil {
		return nil, err
	}
	if out.Offset, err = b.count(q.Offset, "OFFSET"); err != nil {
		return nil, err
	}
	return out, nil
}

// selectItems checks the items of a SELECT in the scope sc, and returns the
// columns of the result and the expression of each column.
func (b *binder) selectItems(list []*syntax.SelectItem, sc *scope) ([]Column, []*Expr, error) {
	var cols []Column
	var items []*Expr
	for _, item := range list {
		if item.Star {
			if sc.table == nil {
				return nil, nil, dberr.New(reasons.InvalidRequest, "a SELECT with no FROM has no columns for '*'")
			}
			if item.Table != nil {
				if err := sc.qualifies(objectParts(item.Table)); err != nil {
					return nil, nil, err
				}
			}
			for pos, c := range sc.table.Columns {
				cols = append(cols, Column{Name: c.Name, Type: c.Type})
				items = append(items, column(pos, c.Type))
			}
			continue
		}
		x, err := b.compile(item.Expr, sc)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case isNull(x.typ):
			return nil, nil, mismatch(item.Expr.Pos(), "the item of the SELECT is NULL alone, which has no type; write CAST(NULL AS <type>)")
		case !x.typ.Complete():
			return nil, nil, mismatch(item.Expr.Pos(), "the value of the parameter does not give its whole type: an empty Array or Map, or a Struct, whose fields have no names, takes its type from a column, and the item of the SELECT has none")
		}
		var name string
		switch {
		case item.Alias != nil:
			name = item.Alias.Name
		case x.Column >= 0:
			name = sc.table.Columns[x.Column].Name
		}
		cols = append(cols, Column{Name: name, Type: x.typ})
		items = append(items, x)
	}
	return cols, items, nil
}

// objectParts returns the names of n, with the namespace first.
func objectParts(n *syntax.ObjectName) []*syntax.Ident {
	if n.Schema != nil {
		return []*syntax.Ident{n.Schema, n.Name}
	}
	return []*syntax.Ident{n.Name}
}

// orderBy checks the items of ORDER BY. An item that is a name alone, and
// the name of an item of the SELECT with AS, sorts by that item. Another
// item is an expression in the scope sc.
func (b *binder) orderBy(order []*syntax.OrderItem, list []*syntax.SelectItem, items []*Expr, sc *scope) ([]SortKey, error) {
	keys := make([]SortKey, len(order))
	for i, o := range order {
		if l, ok := o.Expr.(*syntax.Literal); ok && l.Kind == syntax.LiteralInt {
			return nil, notBuilt("this server does not sort by the position of an item of the SELECT")
		}
		var x *Expr
		if ref, ok := o.Expr.(*syntax.ColumnRef); ok && len(ref.Parts) == 1 {
			pos := 0
			for _, item := range list {
				if item.Star {
					pos += len(sc.table.Columns)
					continue
				}
				if item.Alias != nil && item.Alias.Name == ref.Parts[0].Name {
					x = items[pos]
					break
				}
				pos++
			}
		}
		if x == nil {
			var err error
			if x, err = b.compile(o.Expr, sc); err != nil {
				return nil, err
			}
		}
		if !isNull(x.typ) && !x.typ.Kind().Ordered() {
			return nil, mismatch(o.Expr.Pos(), fmt.Sprintf("ORDER BY takes values of a type with an order, and the expression has the type %s", x.typ))
		}
		// NULL is after every value in an ascending order, and before every
		// value in a descending one, unless NULLS says where it is.
		nullsFirst := o.Desc
		switch o.Nulls {
		case syntax.NullsFirst:
			nullsFirst = true
		case syntax.NullsLast:
			nullsFirst = false
		}
		keys[i] = SortKey{Value: x, Desc: o.Desc, NullsFirst: nullsFirst}
	}
	return keys, nil
}

// count checks the expression e of LIMIT or OFFSET, which clause names. It
// reads no column, and its type is INT64. It returns nil when e is nil. The
// statement checks its value when it runs.
func (b *binder) count(e syntax.Expr, clause string) (*Expr, error) {
	if e == nil {
		return nil, nil
	}
	x, err := b.compileAs(e, &scope{}, expect{t: types.Of(types.Int64)})
	if err != nil {
		return nil, err
	}
	if !isNull(x.typ) && x.typ.Kind() != types.Int64 {
		return nil, mismatch(e.Pos(), fmt.Sprintf("%s takes INT64, and the expression has the type %s", clause, x.typ))
	}
	return x, nil
}
