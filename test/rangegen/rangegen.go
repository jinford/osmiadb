// Package rangegen makes tables, rows, and statements for the check that
// the ranges that EXPLAIN shows agree with the conflicts of a transaction.
//
// It knows the rule of the specification for the conditions that narrow the
// range of a read, and shares no code with the server. A statement keeps
// each term of its conditions with its meaning. From the range columns that
// EXPLAIN shows for each read, Conflicts says whether a write into a key
// conflicts with a transaction that ran the statement: the key meets every
// condition on those columns that has a form that narrows a range, for some
// read of its table.
package rangegen

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
)

// Kind is the kind of a column of a primary key.
type Kind int

// The kinds of the columns of the keys.
const (
	Int64 Kind = iota
	String
	// Decimal is DECIMAL(3, 1).
	Decimal
)

// typeNames holds the name of the type of each kind.
var typeNames = [...]string{Int64: "INT64", String: "STRING", Decimal: "DECIMAL(3, 1)"}

// Value is a value of a column of a key, or NULL. A DECIMAL holds its value
// in hundredths, so that a constant can have more digits after the point
// than the column.
type Value struct {
	Kind Kind
	Null bool
	// Int is the value of an INT64, and the hundredths of a DECIMAL.
	Int int64
	// Str is the value of a STRING.
	Str string
}

// SQL returns v as a literal.
func (v Value) SQL() string {
	switch {
	case v.Null:
		return "NULL"
	case v.Kind == String:
		return "'" + v.Str + "'"
	case v.Kind == Decimal:
		return v.Text()
	}
	return strconv.FormatInt(v.Int, 10)
}

// Text returns the text of a DECIMAL: its digits, with one digit after the
// point, or two when the hundredths need them.
func (v Value) Text() string {
	n, sign := v.Int, ""
	if n < 0 {
		n, sign = -n, "-"
	}
	if n%10 == 0 {
		return fmt.Sprintf("%s%d.%d", sign, n/100, n%100/10)
	}
	return fmt.Sprintf("%s%d.%02d", sign, n/100, n%100)
}

// compare returns the order of a and b, two values of one kind that are not
// NULL.
func compare(a, b Value) int {
	if a.Kind == String {
		return strings.Compare(a.Str, b.Str)
	}
	switch {
	case a.Int < b.Int:
		return -1
	case a.Int > b.Int:
		return 1
	}
	return 0
}

// The values of the columns of the keys of the rows of each kind, and the
// constants of the conditions besides them. A constant of a DECIMAL can have
// a second digit after the point, which no row has: it is between two
// values of the column that are next to each other.
var (
	domains = [...][]Value{
		Int64:   ints(-1, 0, 1, 2, 3),
		String:  strs("a", "b", "c"),
		Decimal: decs(-10, 0, 10, 20, 50),
	}
	constants = [...][]Value{
		Int64:   ints(-2, 4),
		String:  strs("", "aa", "bb", "d"),
		Decimal: decs(-6, -4, 4, 6, 15, 16, 34),
	}
)

func ints(ns ...int64) []Value {
	vs := make([]Value, len(ns))
	for i, n := range ns {
		vs[i] = Value{Kind: Int64, Int: n}
	}
	return vs
}

func strs(ss ...string) []Value {
	vs := make([]Value, len(ss))
	for i, s := range ss {
		vs[i] = Value{Kind: String, Str: s}
	}
	return vs
}

func decs(ns ...int64) []Value {
	vs := make([]Value, len(ns))
	for i, n := range ns {
		vs[i] = Value{Kind: Decimal, Int: n}
	}
	return vs
}

// Table is a generated table: the columns of its primary key, k0, k1, and so
// on, and the column v INT64.
type Table struct {
	Name string
	Key  []Kind
}

// column returns the name of the column i of the key.
func column(i int) string { return "k" + strconv.Itoa(i) }

// Create returns the CREATE TABLE of t.
func (t Table) Create() string {
	var b strings.Builder
	b.WriteString("CREATE TABLE " + t.Name + " (")
	names := make([]string, len(t.Key))
	for i, k := range t.Key {
		names[i] = column(i)
		b.WriteString(names[i] + " " + typeNames[k] + ", ")
	}
	b.WriteString("v INT64, PRIMARY KEY (" + strings.Join(names, ", ") + "))")
	return b.String()
}

// Insert returns the INSERT of the row of t with the key key.
func (t Table) Insert(key []Value) string {
	vs := make([]string, len(key))
	for i, v := range key {
		vs[i] = v.SQL()
	}
	return "INSERT INTO " + t.Name + " VALUES (" + strings.Join(vs, ", ") + ", 0)"
}

// Update returns the UPDATE of the row of t with the key key.
func (t Table) Update(key []Value) string {
	conds := make([]string, len(key))
	for i, v := range key {
		conds[i] = column(i) + " = " + v.SQL()
	}
	return "UPDATE " + t.Name + " SET v = v + 1 WHERE " + strings.Join(conds, " AND ")
}

// SelectRows returns the SELECT of the rows of t: the columns of the key,
// and then v.
func (t Table) SelectRows() string {
	names := make([]string, len(t.Key))
	for i := range t.Key {
		names[i] = column(i)
	}
	return "SELECT " + strings.Join(names, ", ") + ", v FROM " + t.Name
}

// Keys returns every key that a row of t can have: the product of the
// values of its columns.
func (t Table) Keys() [][]Value {
	keys := [][]Value{nil}
	for _, k := range t.Key {
		var next [][]Value
		for _, key := range keys {
			for _, v := range domains[k] {
				next = append(next, append(key[:len(key):len(key)], v))
			}
		}
		keys = next
	}
	return keys
}

// Gen makes tables, rows, and statements from a source of random numbers.
type Gen struct {
	r *rand.Rand
}

// New returns a Gen that takes its choices from r.
func New(r *rand.Rand) *Gen { return &Gen{r: r} }

// Tables returns a table for each kind, named g0, g1, and so on, each with a
// primary key of one to three columns. The first column of the key of each
// table has its kind, so that the ranges of every kind start a key.
func (g *Gen) Tables() []Table {
	ts := make([]Table, len(typeNames))
	for i := range ts {
		ts[i] = Table{Name: "g" + strconv.Itoa(i), Key: []Kind{Kind(i)}}
		for range g.r.IntN(3) {
			ts[i].Key = append(ts[i].Key, Kind(g.r.IntN(len(typeNames))))
		}
	}
	return ts
}

// Rows returns some of the keys of t.
func (g *Gen) Rows(t Table) [][]Value {
	var rows [][]Value
	for _, key := range t.Keys() {
		if g.r.IntN(3) == 0 {
			rows = append(rows, key)
		}
	}
	return rows
}

// Statement is a generated statement on the tables, with the meaning of
// the terms of its conditions.
type Statement struct {
	SQL    string
	Params []Value
	// Tables are the tables that the statement reads, in the order of the
	// text: the first item of FROM, and the second when it joins one.
	Tables []Table
	// left is true when the second table is the right table of a LEFT
	// JOIN.
	left  bool
	terms []term
}

// term is a term of the outermost AND of WHERE or of an ON.
type term struct {
	// on is true for a term of the ON of the second table.
	on bool
	// early is true for a term of WHERE of a join that reads the first
	// table alone, when no term before it reads the second: the join
	// evaluates it on each row of the first table, and reads the second
	// table only for a row for which it is TRUE.
	early bool
	// narrow is true when the term has a form that narrows a range: it
	// compares the column col of the key of the table of the item item with
	// constants, parameters, or columns of the first table.
	narrow    bool
	item, col int
	// value returns the value of the term for the row row of the item, and
	// the row first of the first table. A row holds the values of the
	// columns of the key, and then the value of v. The key alone is enough
	// for a term that narrows a range.
	value func(row, first []Value) truth
}

// truth is a value of the logic of SQL: FALSE, UNKNOWN, or TRUE, in their
// order, so that AND is the least of two values, and OR the greatest.
type truth int

const (
	isFalse truth = iota
	isUnknown
	isTrue
)

// not returns NOT t.
func not(t truth) truth { return isTrue - t }

// compared returns the truth of the comparison of a with b, which holds
// when holds is true for their order. It is UNKNOWN when one is NULL.
func compared(a, b Value, holds func(int) bool) truth {
	switch {
	case a.Null || b.Null:
		return isUnknown
	case holds(compare(a, b)):
		return isTrue
	}
	return isFalse
}

// Conflicts reports whether a write into the row of the table named table
// with the key key conflicts with a transaction that ran s, when EXPLAIN
// shows the range columns cols for each read of s, in their order, and the
// tables held the rows rows, by their names, when s ran. It does when the
// key is in the range of a read of the table: the key meets each term that
// narrows the read on a column of cols. The second table is read for each
// row of the first table in the range of the first read that the join
// keeps.
//
// The specification does not say whether a join keeps a row of the first
// table that an early term of WHERE removes, so certain is false when the
// key is in the range of the second table for such rows alone: the write
// may conflict, or not.
func (s *Statement) Conflicts(table string, key []Value, cols [][]string, rows map[string][][]Value) (conflict, certain bool) {
	maybe := false
	for i, t := range s.Tables {
		if t.Name != table {
			continue
		}
		if i == 0 && s.narrowed(0, cols[0], key, nil) {
			return true, true
		}
		if i != 1 {
			continue
		}
		for _, first := range rows[s.Tables[0].Name] {
			if !s.narrowed(0, cols[0], first, nil) || !s.narrowed(1, cols[1], key, first) {
				continue
			}
			if s.joins(first) {
				return true, true
			}
			maybe = true
		}
	}
	return false, !maybe
}

// joins reports whether each early term of WHERE is TRUE for the row first
// of the first table.
func (s *Statement) joins(first []Value) bool {
	return !slices.ContainsFunc(s.terms, func(t term) bool { return t.early && t.value(first, nil) != isTrue })
}

// narrowed reports whether the key key of the table of the item item meets
// each term that narrows its read on a column of cols, for the row first of
// the first table. The right table of a LEFT JOIN takes the terms of its ON
// alone.
func (s *Statement) narrowed(item int, cols []string, key, first []Value) bool {
	for _, t := range s.terms {
		if !t.narrow || t.item != item || !slices.Contains(cols, column(t.col)) || item == 1 && s.left && !t.on {
			continue
		}
		if t.value(key, first) != isTrue {
			return false
		}
	}
	return true
}

// Statement returns a statement on the tables ts: a SELECT, an UPDATE, or
// a DELETE of one table, or a SELECT of a join of two.
func (g *Gen) Statement(ts []Table) *Statement {
	s := &Statement{}
	if g.r.IntN(2) == 0 {
		t := ts[g.r.IntN(len(ts))]
		s.Tables = []Table{t}
		where := g.where(s, func() int { return 0 }, false)
		switch g.r.IntN(4) {
		case 0:
			s.SQL = "UPDATE " + t.Name + " SET v = v + 1" + where
		case 1:
			s.SQL = "DELETE FROM " + t.Name + where
		default:
			// ORDER BY the first column of the key, ascending, gives the
			// rows in the order of the scan, so that LIMIT can stop it.
			s.SQL = "SELECT * FROM " + t.Name + where
			switch g.r.IntN(4) {
			case 0:
				s.SQL += " ORDER BY " + column(0)
			case 1:
				s.SQL += " ORDER BY " + column(g.r.IntN(len(t.Key))) + []string{"", " DESC"}[g.r.IntN(2)]
			}
			if g.r.IntN(2) == 0 {
				s.SQL += " LIMIT " + strconv.Itoa(1+g.r.IntN(2))
			}
		}
		return s
	}
	a, b := ts[g.r.IntN(len(ts))], ts[g.r.IntN(len(ts))]
	s.Tables = []Table{a, b}
	from := "SELECT * FROM " + a.Name + " AS a "
	switch g.r.IntN(3) {
	case 0:
		s.SQL = from + "CROSS JOIN " + b.Name + " AS b"
	case 1:
		s.left = true
		s.SQL = from + "LEFT JOIN " + b.Name + " AS b ON " + g.on(s)
	default:
		s.SQL = from + "JOIN " + b.Name + " AS b ON " + g.on(s)
	}
	n := len(s.terms)
	s.SQL += g.where(s, func() int { return g.r.IntN(2) }, true)
	for i := n; i < len(s.terms) && s.terms[i].item == 0; i++ {
		s.terms[i].early = true
	}
	return s
}

// on returns the ON of the second table of s: terms on the second table,
// whose values can read the first.
func (g *Gen) on(s *Statement) string {
	var conds []string
	for range g.r.IntN(3) {
		conds = append(conds, g.term(s, 1, true, true))
	}
	if len(conds) == 0 {
		return "TRUE"
	}
	return strings.Join(conds, " AND ")
}

// where returns the WHERE of s, or nothing: terms on the item that item
// gives. The columns have the names of the aliases a and b when aliased is
// true.
func (g *Gen) where(s *Statement, item func() int, aliased bool) string {
	var conds []string
	for range g.r.IntN(4) {
		conds = append(conds, g.term(s, item(), false, aliased))
	}
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

// operand is a value of a condition: its text, and its value for the key
// first of the row of the first table.
type operand struct {
	sql   string
	value func(first []Value) Value
}

// term adds a term on the table of the item item of s to s, and returns its
// text. on is true for a term of the ON of the second table.
func (g *Gen) term(s *Statement, item int, on, aliased bool) string {
	t := s.Tables[item]
	name := func(col string) string {
		if aliased {
			return string(rune('a'+item)) + "." + col
		}
		return col
	}
	if g.r.IntN(6) == 0 {
		// A condition on the column v narrows nothing.
		v := len(t.Key)
		n := Value{Kind: Int64, Int: int64(g.r.IntN(2))}
		ops := []struct {
			sql   string
			value func(row []Value) truth
		}{
			{" = " + n.SQL(), func(row []Value) truth { return compared(row[v], n, func(c int) bool { return c == 0 }) }},
			{" >= " + n.SQL(), func(row []Value) truth { return compared(row[v], n, func(c int) bool { return c >= 0 }) }},
			{" IS NOT NULL", func([]Value) truth { return isTrue }},
		}
		op := ops[g.r.IntN(len(ops))]
		s.terms = append(s.terms, term{on: on, item: item, value: func(row, _ []Value) truth { return op.value(row) }})
		return name("v") + op.sql
	}
	// The first column of the key starts every range, so half of the
	// terms are on it.
	col := 0
	if g.r.IntN(2) == 0 {
		col = g.r.IntN(len(t.Key))
	}
	kind := t.Key[col]
	c := name(column(col))
	x := func() operand { return g.operand(s, item, kind) }
	tm := term{on: on, item: item, col: col, narrow: true}
	// cmp returns the truth of the comparison of the column with o, which
	// holds when holds is true for their order.
	cmp := func(o operand, holds func(int) bool) func(row, first []Value) truth {
		return func(row, first []Value) truth { return compared(row[col], o.value(first), holds) }
	}
	eq := func(c int) bool { return c == 0 }
	in := func(list []operand) func(row, first []Value) truth {
		return func(row, first []Value) truth {
			t := isFalse
			for _, o := range list {
				t = max(t, cmp(o, eq)(row, first))
			}
			return t
		}
	}
	between := func(lo, hi operand) func(row, first []Value) truth {
		return func(row, first []Value) truth {
			return min(cmp(lo, func(c int) bool { return c >= 0 })(row, first), cmp(hi, func(c int) bool { return c <= 0 })(row, first))
		}
	}
	var sql string
	compare := func(op string, holds func(int) bool) {
		v := x()
		if g.r.IntN(2) == 0 {
			sql = c + " " + op + " " + v.sql
		} else {
			sql = v.sql + " " + flipped[op] + " " + c
		}
		tm.value = cmp(v, holds)
	}
	switch g.r.IntN(14) {
	case 0, 1, 2:
		compare("=", eq)
	case 3, 4, 5:
		list := make([]operand, 1+g.r.IntN(4))
		texts := make([]string, len(list))
		for i := range list {
			list[i] = x()
			texts[i] = list[i].sql
		}
		sql = c + " IN (" + strings.Join(texts, ", ") + ")"
		tm.value = in(list)
	case 6, 7, 8:
		ops := []string{"<", "<=", ">", ">="}
		op := ops[g.r.IntN(len(ops))]
		compare(op, map[string]func(int) bool{
			"<":  func(c int) bool { return c < 0 },
			"<=": func(c int) bool { return c <= 0 },
			">":  func(c int) bool { return c > 0 },
			">=": func(c int) bool { return c >= 0 },
		}[op])
	case 9:
		lo, hi := x(), x()
		sql = c + " BETWEEN " + lo.sql + " AND " + hi.sql
		tm.value = between(lo, hi)
	case 10:
		// No column of a key is NULL.
		sql = c + " IS NULL"
		tm.value = func([]Value, []Value) truth { return isFalse }
	default:
		// A form that narrows nothing. The operands are made in the order
		// of the text, which numbers the parameters.
		tm.narrow = false
		switch g.r.IntN(6) {
		case 0:
			v := x()
			sql = c + " != " + v.sql
			tm.value = cmp(v, func(c int) bool { return c != 0 })
		case 1:
			v, w := x(), x()
			sql = c + " NOT IN (" + v.sql + ", " + w.sql + ")"
			f := in([]operand{v, w})
			tm.value = func(row, first []Value) truth { return not(f(row, first)) }
		case 2:
			sql = c + " IS NOT NULL"
			tm.value = func([]Value, []Value) truth { return isTrue }
		case 3:
			v := x()
			sql = "NOT " + c + " = " + v.sql
			f := cmp(v, eq)
			tm.value = func(row, first []Value) truth { return not(f(row, first)) }
		case 4:
			v, w := x(), x()
			sql = "(" + c + " = " + v.sql + " OR " + c + " = " + w.sql + ")"
			tm.value = in([]operand{v, w})
		default:
			v, w := x(), x()
			sql = c + " NOT BETWEEN " + v.sql + " AND " + w.sql
			f := between(v, w)
			tm.value = func(row, first []Value) truth { return not(f(row, first)) }
		}
	}
	s.terms = append(s.terms, tm)
	return sql
}

// flipped holds the operator that compares b with a, for each operator that
// compares a with b.
var flipped = map[string]string{"=": "=", "<": ">", "<=": ">=", ">": "<", ">=": "<="}

// operand returns a value of the kind kind for a condition on the table of
// the item item of s: a literal, NULL, a parameter, which it adds to s, or
// a column of the key of the first table when item is the second.
func (g *Gen) operand(s *Statement, item int, kind Kind) operand {
	if item == 1 {
		var cols []int
		for i, k := range s.Tables[0].Key {
			if k == kind {
				cols = append(cols, i)
			}
		}
		if len(cols) > 0 && g.r.IntN(3) == 0 {
			col := cols[g.r.IntN(len(cols))]
			return operand{sql: "a." + column(col), value: func(first []Value) Value { return first[col] }}
		}
	}
	switch n := g.r.IntN(40); {
	case n == 0:
		return fixed("NULL", Value{Kind: kind, Null: true})
	case n < 8:
		// A parameter of a DECIMAL has the digits of the column, so that it
		// takes the type of the column.
		v := g.pick(domains[kind])
		s.Params = append(s.Params, v)
		return fixed("?", v)
	case n < 16:
		v := g.pick(constants[kind])
		return fixed(v.SQL(), v)
	}
	v := g.pick(domains[kind])
	return fixed(v.SQL(), v)
}

// fixed returns the operand with the text sql and the value v.
func fixed(sql string, v Value) operand {
	return operand{sql: sql, value: func([]Value) Value { return v }}
}

// pick returns one of vs.
func (g *Gen) pick(vs []Value) Value { return vs[g.r.IntN(len(vs))] }
