package querygen

import (
	"strconv"
	"strings"
)

// columns returns the columns of sc and of the scopes around it whose type
// has the base of t, each with the level of its scope.
func columns(sc *scope, t *typ) (refs []ref, levels []int) {
	for ; sc != nil; sc = sc.outer {
		for _, c := range sc.cols {
			if c.t.base() == t.base() {
				refs = append(refs, c)
				levels = append(levels, sc.level)
			}
		}
	}
	return refs, levels
}

// column returns the text of a column of sc or of a scope around it whose
// type has the base of t, mostly of sc itself, and records the level that
// it reads. ok is false when no column has the type.
func (g *Gen) column(sc *scope, t *typ) (text string, ok bool) {
	refs, levels := columns(sc, t)
	if len(refs) == 0 {
		return "", false
	}
	i := g.r.IntN(len(refs))
	if levels[i] != sc.level && g.r.IntN(2) == 0 {
		// A column of the level itself, when it has one, half of the
		// times that the choice fell on an outer level.
		for j, l := range levels {
			if l == sc.level {
				i = j
				break
			}
		}
	}
	g.lowest = min(g.lowest, levels[i])
	return refs[i].text, true
}

// exprType returns a type for an expression of sc: mostly the type of a
// column that sc reads, so that the expression depends on the rows.
func (g *Gen) exprType(sc *scope) *typ {
	if g.r.IntN(4) > 0 {
		var all []ref
		for s := sc; s != nil; s = s.outer {
			all = append(all, s.cols...)
		}
		if len(all) > 0 {
			t := *pick(g, all).t
			t.null = false
			return &t
		}
	}
	return pick(g, exprTypes)
}

// expr returns an expression of sc whose type has the base of t. depth is
// the depth of the operators that it can still nest.
func (g *Gen) expr(sc *scope, t *typ, depth int) string {
	for {
		switch n := g.r.IntN(10); {
		case n < 4:
			if c, ok := g.column(sc, t); ok {
				return c
			}
		case n < 6 || depth == 0:
			return g.literal(t)
		case n < 7:
			if s, ok := g.general(sc, t, depth-1); ok {
				return s
			}
		default:
			if s, ok := g.derived(sc, t, depth-1); ok {
				return s
			}
		}
	}
}

// operand returns the first operand of a comparison of sc, whose type has
// the base of t: most often a column, so that the comparison depends on
// the rows.
func (g *Gen) operand(sc *scope, t *typ, depth int) string {
	if g.r.IntN(4) > 0 {
		if c, ok := g.column(sc, t); ok {
			return c
		}
	}
	return g.expr(sc, t, depth)
}

// keyCond returns a condition on the key of a table of the level of sc, of a
// form that narrows the range of its read: the key compared with a constant
// or with a column of another item. ok is false when the level reads no
// table.
func (g *Gen) keyCond(sc *scope) (string, bool) {
	var keys, others []ref
	for _, c := range sc.cols {
		switch {
		case strings.HasSuffix(c.text, ".id"):
			keys = append(keys, c)
		case c.t.base() == int64Type.base():
			others = append(others, c)
		}
	}
	if len(keys) == 0 {
		return "", false
	}
	k := pick(g, keys)
	v := func() string {
		var vs []string
		for _, o := range others {
			if !strings.HasPrefix(o.text, strings.TrimSuffix(k.text, "id")) {
				vs = append(vs, o.text)
			}
		}
		if len(vs) > 0 && g.r.IntN(3) == 0 {
			return pick(g, vs)
		}
		return g.one("0", "1", "2", "3", "4", "5", "8")
	}
	switch g.r.IntN(4) {
	case 0:
		return k.text + " " + g.one("=", "<", "<=", ">", ">=") + " " + v(), true
	case 1:
		return v() + " " + g.one("=", "<", "<=", ">", ">=") + " " + k.text, true
	case 2:
		return k.text + " BETWEEN " + v() + " AND " + v(), true
	}
	if g.r.IntN(4) == 0 {
		return k.text + " IS NULL", true
	}
	return k.text + " IN (" + v() + ", " + v() + ")", true
}

// paren returns s in parentheses.
func paren(s string) string { return "(" + s + ")" }

// general returns an expression of the forms that make a value of any
// type: CASE, COALESCE, NULLIF, and a subquery that gives one value.
func (g *Gen) general(sc *scope, t *typ, depth int) (string, bool) {
	switch g.r.IntN(5) {
	case 0:
		s := "CASE WHEN " + g.pred(sc, depth) + " THEN " + g.expr(sc, t, depth)
		if g.r.IntN(3) == 0 {
			s += " WHEN " + g.pred(sc, depth) + " THEN " + g.expr(sc, t, depth)
		}
		if !t.holdsNull() || g.r.IntN(3) > 0 {
			s += " ELSE " + g.expr(sc, t, depth)
		}
		return s + " END", true
	case 1:
		u := g.exprType(sc)
		s := "CASE " + paren(g.expr(sc, u, depth))
		for range 1 + g.r.IntN(2) {
			s += " WHEN " + paren(g.expr(sc, u, depth)) + " THEN " + paren(g.expr(sc, t, depth))
		}
		if !t.holdsNull() || g.r.IntN(3) > 0 {
			s += " ELSE " + paren(g.expr(sc, t, depth))
		}
		return s + " END", true
	case 2:
		return "COALESCE(" + g.expr(sc, t, depth) + ", " + g.expr(sc, t, depth) + ")", true
	case 3:
		if !t.holdsNull() {
			return "", false
		}
		return "NULLIF(" + g.expr(sc, t, depth) + ", " + g.expr(sc, t, depth) + ")", true
	}
	if sc.level >= maxLevel || g.noSub {
		return "", false
	}
	return paren(g.subquery(sc, shape{types: []*typ{t}, one: true})), true
}

// derived returns an expression of an operator or a function whose result
// has the base of t: arithmetic on t, or a part or a measure of a value of
// another type. ok is false when the choice has no form for t.
func (g *Gen) derived(sc *scope, t *typ, depth int) (string, bool) {
	e := func(u *typ) string { return paren(g.expr(sc, u, depth)) }
	switch t.base() {
	case boolType.base():
		return g.pred(sc, depth), true
	case int64Type.base():
		switch g.r.IntN(13) {
		case 0:
			return e(t) + g.one(" + ", " - ", " * ") + e(t), true
		case 1:
			// A divisor that is not a constant can be 0.
			d := g.one("1", "2", "3", "-2")
			if g.r.IntN(4) == 0 {
				d = e(t)
			}
			return e(t) + g.one(" / ", " % ") + d, true
		case 2:
			return "-" + e(t), true
		case 3:
			return "abs" + e(t), true
		case 4:
			return "char_length" + e(stringType), true
		case 5:
			return "byte_length" + e(g.one2(stringType, bytesType)), true
		case 6:
			return "length" + e(g.one2(int64sType, stringsType)), true
		case 7:
			return e(dateType) + " - " + e(dateType), true
		case 8:
			return e(recordType) + ".a", true
		case 9:
			return e(mapType) + "['" + g.of(jsonKeys) + "']", true
		case 10:
			// An index past the end fails.
			if g.r.IntN(3) == 0 {
				return e(int64sType) + "[" + g.one("1", "2") + "]", true
			}
		case 11:
			return "CAST(" + g.expr(sc, float64Type, depth) + " AS INT64)", true
		case 12:
			return "CAST(" + g.expr(sc, uint64Type, depth) + " AS INT64)", true
		}
	case uint64Type.base():
		switch g.r.IntN(3) {
		case 0:
			return e(t) + g.one(" + ", " * ") + e(t), true
		case 1:
			return "abs" + e(t), true
		case 2:
			return "CAST(abs" + e(int64Type) + " AS UINT64)", true
		}
	case decimalType.base():
		return "CAST(" + g.expr(sc, int64Type, depth) + " AS " + t.base() + ")", true
	case sumType.base():
		switch g.r.IntN(3) {
		case 0:
			return e(g.one2(decimalType, sumType)) + g.one(" + ", " - ") + e(g.one2(decimalType, sumType)), true
		case 1:
			return e(decimalType) + " * " + g.one("2", "-1", "0"), true
		case 2:
			return "-" + e(sumType), true
		}
	case float64Type.base():
		switch g.r.IntN(5) {
		case 0:
			return e(t) + g.one(" + ", " - ", " * ") + e(t), true
		case 1:
			return e(t) + " / " + g.one("2e0", "-4e0", "0.5e0"), true
		case 2:
			return "-" + e(t), true
		case 3:
			return "abs" + e(t), true
		case 4:
			return "CAST(" + g.expr(sc, g.one2(int64Type, decimalType), depth) + " AS FLOAT64)", true
		}
	case stringType.base():
		switch g.r.IntN(8) {
		case 0:
			return e(t) + " || " + e(t), true
		case 1:
			return g.one("lower", "upper") + e(t), true
		case 2:
			return e(recordType) + ".b", true
		case 3:
			return e(jsonType) + "->>'" + g.of(jsonKeys) + "'", true
		case 4:
			return "json_value(" + g.expr(sc, jsonType, depth) + ", " + g.of(jsonPaths) + ")", true
		case 5:
			return "CAST(" + g.expr(sc, g.one2(int64Type, dateType, uuidType, decimalType, float64Type, timeType, intervalType, boolType), depth) + " AS STRING)", true
		case 6:
			if g.r.IntN(3) == 0 {
				return e(stringsType) + "[1]", true
			}
		case 7:
			return "CAST(" + g.expr(sc, bytesType, depth) + " AS STRING)", true
		}
	case bytesType.base():
		switch g.r.IntN(2) {
		case 0:
			return e(t) + " || " + e(t), true
		case 1:
			return "CAST(" + g.expr(sc, stringType, depth) + " AS BYTES)", true
		}
	case timeType.base():
		switch g.r.IntN(2) {
		case 0:
			return e(t) + g.one(" + ", " - ") + e(intervalType), true
		case 1:
			return "CAST(" + g.expr(sc, dateType, depth) + " AS TIMESTAMP)", true
		}
	case dateType.base():
		switch g.r.IntN(2) {
		case 0:
			return e(t) + g.one(" + ", " - ") + g.one("INTERVAL '1 day'", "INTERVAL '2 days'", "INTERVAL '0 seconds'"), true
		case 1:
			return "CAST(" + g.expr(sc, timeType, depth) + " AS DATE)", true
		}
	case intervalType.base():
		switch g.r.IntN(3) {
		case 0:
			return e(timeType) + " - " + e(timeType), true
		case 1:
			return e(t) + g.one(" + ", " - ") + e(t), true
		case 2:
			return e(t) + " * " + g.one("2", "-1", "0"), true
		}
	case jsonType.base():
		switch g.r.IntN(3) {
		case 0:
			return e(t) + "->'" + g.of(jsonKeys) + "'", true
		case 1:
			return "json_query(" + g.expr(sc, t, depth) + ", " + g.of(jsonPaths) + ")", true
		case 2:
			return "CAST(" + g.expr(sc, g.one2(recordType, mapType, int64sType), depth) + " AS JSON)", true
		}
	}
	return "", false
}

// one2 returns one of the types ts.
func (g *Gen) one2(ts ...*typ) *typ { return ts[g.r.IntN(len(ts))] }

// pred returns a condition of sc: an expression of the type BOOL. depth is
// the depth of the operators that it can still nest.
func (g *Gen) pred(sc *scope, depth int) string {
	for {
		switch n := g.r.IntN(22); {
		case n < 2:
			if c, ok := g.keyCond(sc); ok {
				return c
			}
		case n < 8:
			t := g.exprType(sc)
			op := g.one("=", "!=", "<>")
			if t.ordered() {
				op = g.one("=", "!=", "<", "<=", ">", ">=")
			}
			return paren(g.operand(sc, t, depth)) + " " + op + " " + paren(g.expr(sc, t, depth))
		case n < 9:
			return paren(g.operand(sc, g.exprType(sc), depth)) + g.one(" IS NULL", " IS NOT NULL")
		case n < 10:
			t := g.exprType(sc)
			return paren(g.operand(sc, t, depth)) + g.one(" IS DISTINCT FROM ", " IS NOT DISTINCT FROM ") + paren(g.expr(sc, t, depth))
		case n < 11:
			t := g.exprType(sc)
			if !t.ordered() {
				continue
			}
			return paren(g.operand(sc, t, depth)) + g.one(" BETWEEN ", " NOT BETWEEN ") + paren(g.expr(sc, t, depth)) + " AND " + paren(g.expr(sc, t, depth))
		case n < 12:
			t := g.exprType(sc)
			s := paren(g.operand(sc, t, depth)) + g.one(" IN (", " NOT IN (")
			for i := range 1 + g.r.IntN(3) {
				if i > 0 {
					s += ", "
				}
				s += paren(g.expr(sc, t, depth))
			}
			return s + ")"
		case n < 13:
			return paren(g.operand(sc, stringType, depth)) + g.one(" LIKE ", " NOT LIKE ") + g.of(likePatterns)
		case n < 15:
			if depth == 0 {
				continue
			}
			return paren(g.pred(sc, depth-1)) + g.one(" AND ", " OR ") + paren(g.pred(sc, depth-1))
		case n < 16:
			if depth == 0 {
				continue
			}
			return "NOT " + paren(g.pred(sc, depth-1))
		case n < 17:
			if sc.level >= maxLevel || g.noSub {
				continue
			}
			return g.one("", "NOT ") + "EXISTS (" + g.subquery(sc, shape{limit: true}) + ")"
		case n < 18:
			if sc.level >= maxLevel || g.noSub {
				continue
			}
			t := g.exprType(sc)
			return paren(g.operand(sc, t, depth)) + g.one(" IN (", " NOT IN (") + g.subquery(sc, shape{types: []*typ{t}, limit: true}) + ")"
		case n < 19:
			switch g.r.IntN(5) {
			case 0:
				a := g.one2(int64sType, stringsType)
				return "has(" + g.expr(sc, a, depth) + ", " + g.expr(sc, a.elem, depth) + ")"
			case 1:
				a := g.one2(int64sType, stringsType)
				return g.one("has_any(", "has_all(") + g.expr(sc, a, depth) + ", " + g.expr(sc, a, depth) + ")"
			case 2:
				return "json_exists(" + g.expr(sc, jsonType, depth) + ", " + g.of(jsonPaths) + ")"
			case 3:
				return "json_contains(" + g.expr(sc, jsonType, depth) + ", " + g.expr(sc, jsonType, depth) + ")"
			case 4:
				return paren(g.expr(sc, recordType, depth)) + ".a " + g.one("=", ">", "<=") + " " + strconv.Itoa(g.r.IntN(3))
			}
		case n < 21:
			if c, ok := g.column(sc, boolType); ok {
				return c
			}
		default:
			if depth == 0 {
				return g.literal(boolType)
			}
			if s, ok := g.general(sc, boolType, depth-1); ok {
				return s
			}
		}
	}
}
