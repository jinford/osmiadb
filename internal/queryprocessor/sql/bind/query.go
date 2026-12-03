package bind

import (
	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// Query is a query after bind: the query of the statement SELECT, or a
// subquery.
type Query struct {
	// From holds the items of FROM, in the order of the statement. It is
	// empty when the query has no FROM. The row of the query holds the
	// columns of the items, in this order.
	From []FromItem
	// Where is the condition of WHERE, or nil.
	Where *Expr
	// Grouping is what GROUP BY and HAVING add.
	Grouping
	// Columns are the columns of the result, and Items the expression of
	// each column.
	Columns []Column
	Items   []*Expr
	// Distinct is true when the query gives each row of its result once:
	// SELECT DISTINCT.
	Distinct bool
	// Union is what UNION adds.
	Union
	// Order holds the items of ORDER BY. Their expressions read the row
	// that Items read, or the row of the result when OrderByResult is true:
	// the values of Items, in their order.
	Order         []SortKey
	OrderByResult bool
	// Limit and Offset are the expressions of LIMIT and OFFSET, each nil
	// when the query does not have it. Each has the type INT64.
	Limit, Offset *Expr
}

// selectPart is a SELECT part of a query after the bind of its clauses, with
// what the clauses of the query after it read.
type selectPart struct {
	query *Query
	// sc is the scope of the expressions of ORDER BY.
	sc *scope
	// aliases holds the items of the SELECT with AS, by the name that AS
	// gives. The first item of a name has it.
	aliases map[string]*Expr
}

// orderByResult makes ORDER BY of the query of sel read the rows of its
// result, and not the rows that the items of the SELECT read: a name in
// ORDER BY is then the name of a column of the result. A step calls it when
// the rows of the result are not one for each row that the items read, as
// with DISTINCT and UNION. The planner then evaluates the items before it
// sorts.
func (sel *selectPart) orderByResult() {
	sel.sc = sel.sc.resultScope(sel.query.Columns)
	sel.aliases = nil
	sel.query.OrderByResult = true
}

// bindSelect binds the statement SELECT.
func (b *binder) bindSelect(q *syntax.Query) (Statement, error) {
	bound, err := b.bindQuery(q, newScope(nil))
	if err != nil {
		return nil, err
	}
	return &Select{Query: *bound}, nil
}

// bindQuery binds the query q: [WITH ...] SELECT ... [UNION ...] [ORDER BY
// <expression> [ASC | DESC], ...] [LIMIT <n>] [OFFSET <n>]. sc is the scope
// of the query level of q, with no relation: its parent is the scope of the
// level that encloses q.
//
// The clauses bind in this order, each in the step of its area: WITH, the
// first SELECT part, UNION, ORDER BY, LIMIT, and OFFSET.
func (b *binder) bindQuery(q *syntax.Query, sc *scope) (*Query, error) {
	if q.Offset != nil && len(q.OrderBy) == 0 {
		return nil, dberr.New(reasons.InvalidRequest, "OFFSET needs ORDER BY: without an order, the rows that OFFSET skips are not defined")
	}
	for _, s := range q.Selects {
		if s.From != nil {
			sc.level.items = max(sc.level.items, 1+len(s.From.Joins))
		}
	}
	if err := b.bindWith(q, sc); err != nil {
		return nil, err
	}
	sel, err := b.bindSelectPart(q.Selects[0], sc)
	if err != nil {
		return nil, err
	}
	if err := b.bindUnion(q, sc, &sel); err != nil {
		return nil, err
	}
	out := sel.query
	if out.Order, err = b.orderBy(q.OrderBy, sel); err != nil {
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

// bindSelectPart binds one SELECT part of a query: SELECT [DISTINCT]
// <items> [FROM <item> [<join> ...]] [WHERE <condition>] [GROUP BY ...]
// [HAVING ...]. sc is the scope of the query level, with no relation.
//
// The clauses bind in this order, each in the step of its area: FROM, WHERE,
// GROUP BY and HAVING, the items, and DISTINCT. A step that changes the
// names that the clauses after it read returns their scope.
func (b *binder) bindSelectPart(s *syntax.Select, sc *scope) (selectPart, error) {
	out := &Query{}
	var err error
	if out.From, err = b.bindFrom(s.From, sc); err != nil {
		return selectPart{}, err
	}
	if s.Where != nil {
		if out.Where, err = b.condition(s.Where, sc, "WHERE"); err != nil {
			return selectPart{}, err
		}
	}
	if sc, err = b.bindGroup(s, sc, out); err != nil {
		return selectPart{}, err
	}
	sel := selectPart{query: out, sc: sc}
	if out.Columns, out.Items, sel.aliases, err = b.selectItems(s.Items, sc); err != nil {
		return selectPart{}, err
	}
	if err := b.bindDistinct(s, &sel); err != nil {
		return selectPart{}, err
	}
	return sel, nil
}
