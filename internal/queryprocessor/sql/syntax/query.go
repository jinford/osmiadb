package syntax

import "strings"

// query parses a query: [WITH ...] SELECT ... [UNION ...] [ORDER BY ...]
// [LIMIT ...] [OFFSET ...].
//
// The items of the FROM of the query are levels of nesting around
// everything that the query holds. The parser reads the items of a SELECT
// before its FROM, so it counts the items of FROM at the end of the query:
// it adds their number to the deepest level of what the query holds.
func (p *parser) query() *Query {
	around := p.high
	p.high = p.depth
	q := p.clauses()
	items := 0
	for _, s := range q.Selects {
		if s.From != nil {
			items = max(items, 1+len(s.From.Joins))
		}
	}
	p.nests(p.high + items)
	p.high = max(around, p.high+items)
	return q
}

// clauses parses the clauses of a query.
func (p *parser) clauses() *Query {
	q := &Query{At: p.peek().pos}
	if p.acceptKeyword("WITH") {
		for {
			name := p.ident("the name of a query")
			p.expectKeyword("AS")
			p.expect(tLParen)
			p.enter()
			sub := p.query()
			p.leave()
			p.expect(tRParen)
			q.With = append(q.With, &CTE{Name: name, Query: sub})
			if p.peek().kind != tComma {
				break
			}
			p.advance()
		}
	}
	q.Selects = append(q.Selects, p.selectCore())
	for p.isKeyword("UNION") {
		at := p.advance().pos
		q.Unions = append(q.Unions, Union{At: at, All: p.acceptKeyword("ALL")})
		q.Selects = append(q.Selects, p.selectCore())
	}
	if p.acceptKeyword("ORDER") {
		p.expectKeyword("BY")
		for {
			item := &OrderItem{Expr: p.expr()}
			if !p.acceptKeyword("ASC") {
				item.Desc = p.acceptKeyword("DESC")
			}
			if p.acceptKeyword("NULLS") {
				switch {
				case p.acceptKeyword("FIRST"):
					item.Nulls = NullsFirst
				case p.acceptKeyword("LAST"):
					item.Nulls = NullsLast
				default:
					p.unexpected("FIRST or LAST")
				}
			}
			q.OrderBy = append(q.OrderBy, item)
			if p.peek().kind != tComma {
				break
			}
			p.advance()
		}
	}
	if p.acceptKeyword("LIMIT") {
		q.Limit = p.expr()
	}
	if p.acceptKeyword("OFFSET") {
		q.Offset = p.expr()
	}
	return q
}

// selectCore parses SELECT ... [FROM ...] [WHERE ...] [GROUP BY ...]
// [HAVING ...].
func (p *parser) selectCore() *Select {
	s := &Select{At: p.expectKeyword("SELECT")}
	s.Distinct = p.acceptKeyword("DISTINCT")
	s.Items = p.selectItems()
	if p.acceptKeyword("FROM") {
		s.From = p.from()
	}
	if p.acceptKeyword("WHERE") {
		s.Where = p.expr()
	}
	if p.acceptKeyword("GROUP") {
		p.expectKeyword("BY")
		s.GroupBy = p.exprList()
	}
	if p.acceptKeyword("HAVING") {
		s.Having = p.expr()
	}
	return s
}

// selectItems parses the list of a SELECT or of RETURNING.
func (p *parser) selectItems() []*SelectItem {
	var items []*SelectItem
	for {
		items = append(items, p.selectItem())
		if p.peek().kind != tComma {
			return items
		}
		p.advance()
	}
}

// selectItem parses '*', <table>.*, or an expression with an optional AS.
func (p *parser) selectItem() *SelectItem {
	t := p.peek()
	if t.kind == tStar {
		p.advance()
		return &SelectItem{At: t.pos, Star: true}
	}
	if isName(t) && p.peekAt(1).kind == tDot {
		switch {
		case p.peekAt(2).kind == tStar:
			name := &ObjectName{Name: p.ident("a name")}
			p.advance()
			p.advance()
			return &SelectItem{At: t.pos, Star: true, Table: name}
		case isName(p.peekAt(2)) && p.peekAt(3).kind == tDot && p.peekAt(4).kind == tStar:
			name := &ObjectName{Schema: p.ident("a name")}
			p.advance()
			name.Name = p.ident("a name")
			p.advance()
			p.advance()
			return &SelectItem{At: t.pos, Star: true, Table: name}
		}
	}
	item := &SelectItem{At: t.pos, Expr: p.expr()}
	item.Alias = p.alias()
	return item
}

// isName says whether the token t is a name.
func isName(t token) bool { return t.kind == tIdent || t.kind == tQuotedIdent }

// from parses the tables of FROM and their joins. LEFT OUTER JOIN is LEFT
// JOIN: OUTER is a word of this place alone, and no reserved word. A comma
// is followed only by unnest(...), and joins it as CROSS JOIN does.
func (p *parser) from() *From {
	f := &From{First: p.tableRef()}
	for {
		t := p.peek()
		if t.kind == tComma {
			if n := p.peekAt(1); n.kind != tIdent || !strings.EqualFold(n.text, "unnest") || p.peekAt(2).kind != tLParen {
				return f
			}
			p.advance()
			f.Joins = append(f.Joins, &Join{At: t.pos, Kind: JoinCross, Table: p.tableRef()})
			continue
		}
		var kind JoinKind
		switch {
		case isKeyword(t, "JOIN"):
			kind = JoinInner
		case isKeyword(t, "INNER"):
			kind = JoinInner
			p.advance()
		case isKeyword(t, "LEFT"):
			kind = JoinLeft
			p.advance()
			p.acceptKeyword("OUTER")
		case isKeyword(t, "CROSS"):
			kind = JoinCross
			p.advance()
		default:
			return f
		}
		p.expectKeyword("JOIN")
		j := &Join{At: t.pos, Kind: kind, Table: p.tableRef()}
		if kind != JoinCross {
			p.expectKeyword("ON")
			j.On = p.expr()
		}
		f.Joins = append(f.Joins, j)
	}
}

// tableRef parses a table by its name, or a function that returns a table,
// with an optional AS.
func (p *parser) tableRef() TableRef {
	if p.peek().kind == tIdent && p.peekAt(1).kind == tLParen {
		f := &TableFunc{Name: p.ident("the name of a function")}
		p.advance()
		p.enter()
		if p.peek().kind != tRParen {
			f.Args = p.exprList()
		}
		p.leave()
		p.expect(tRParen)
		f.Alias = p.alias()
		return f
	}
	t := &TableName{Name: p.objectName("the name of a table")}
	t.Alias = p.alias()
	return t
}
