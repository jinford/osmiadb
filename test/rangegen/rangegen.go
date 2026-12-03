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

// SelectKeys returns the SELECT of the keys of the rows of t.
func (t Table) SelectKeys() string {
	names := make([]string, len(t.Key))
	for i := range t.Key {
		names[i] = column(i)
	}
	return "SELECT " + strings.Join(names, ", ") + " FROM " + t.Name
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
	// narrow is true when the term has a form that narrows a range: it
	// compares the column col of the key of the table of the item item with
	// constants, parameters, or columns of the first table.
	narrow    bool
	item, col int
	// holds reports whether the term is TRUE for the key key of the row of
	// the item, and the key first of the row of the first table.
	holds func(key, first []Value) bool
}

// Conflicts reports whether a write into the row of the table named table
// with the key key conflicts with a transaction that ran s, when EXPLAIN
// shows the range columns cols for each read of s, in their order, and the
// tables held the keys keys, by their names, when s ran. It does when the
// key is in the range of a read of the table: the key meets each term that
// narrows the read on a column of cols. The second table is read for each
// row of the first table in the range of the first read.
func (s *Statement) Conflicts(table string, key []Value, cols [][]string, keys map[string][][]Value) bool {
	for i, t := range s.Tables {
		if t.Name != table {
			continue
		}
		if i == 0 && s.narrowed(0, cols[0], key, nil) {
			return true
		}
		if i == 1 && slices.ContainsFunc(keys[s.Tables[0].Name], func(first []Value) bool {
			return s.narrowed(0, cols[0], first, nil) && s.narrowed(1, cols[1], key, first)
		}) {
			return true
		}
	}
	return false
}

// narrowed reports whether the key key of the table of the item item meets
// each term that narrows its read on a column of cols, for the key first of
// the row of the first table. The right table of a LEFT JOIN takes the terms
// of its ON alone.
func (s *Statement) narrowed(item int, cols []string, key, first []Value) bool {
	for _, t := range s.terms {
		if !t.narrow || t.item != item || !slices.Contains(cols, column(t.col)) || item == 1 && s.left && !t.on {
			continue
		}
		if !t.holds(key, first) {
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
	s.SQL += g.where(s, func() int { return g.r.IntN(2) }, true)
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
		s.terms = append(s.terms, term{on: on, item: item})
		return name("v") + []string{" = 0", " >= 1", " IS NOT NULL"}[g.r.IntN(3)]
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
	var sql string
	cmp := func(op string, holds func(int) bool) {
		v := x()
		if g.r.IntN(2) == 0 {
			sql = c + " " + op + " " + v.sql
		} else {
			sql = v.sql + " " + flipped[op] + " " + c
		}
		tm.holds = func(key, first []Value) bool {
			w := v.value(first)
			return !w.Null && holds(compare(key[col], w))
		}
	}
	switch g.r.IntN(14) {
	case 0, 1, 2:
		cmp("=", func(c int) bool { return c == 0 })
	case 3, 4, 5:
		list := make([]operand, 1+g.r.IntN(4))
		texts := make([]string, len(list))
		for i := range list {
			list[i] = x()
			texts[i] = list[i].sql
		}
		sql = c + " IN (" + strings.Join(texts, ", ") + ")"
		tm.holds = func(key, first []Value) bool {
			return slices.ContainsFunc(list, func(o operand) bool {
				w := o.value(first)
				return !w.Null && compare(key[col], w) == 0
			})
		}
	case 6, 7, 8:
		ops := []string{"<", "<=", ">", ">="}
		op := ops[g.r.IntN(len(ops))]
		cmp(op, map[string]func(int) bool{
			"<":  func(c int) bool { return c < 0 },
			"<=": func(c int) bool { return c <= 0 },
			">":  func(c int) bool { return c > 0 },
			">=": func(c int) bool { return c >= 0 },
		}[op])
	case 9:
		lo, hi := x(), x()
		sql = c + " BETWEEN " + lo.sql + " AND " + hi.sql
		tm.holds = func(key, first []Value) bool {
			l, h := lo.value(first), hi.value(first)
			return !l.Null && !h.Null && compare(key[col], l) >= 0 && compare(key[col], h) <= 0
		}
	case 10:
		sql = c + " IS NULL"
		tm.holds = func([]Value, []Value) bool { return false }
	default:
		// A form that narrows nothing.
		// The operands are made in the order of the text, which numbers
		// the parameters.
		tm.narrow = false
		switch g.r.IntN(6) {
		case 0:
			sql = c + " != " + x().sql
		case 1:
			sql = c + " NOT IN (" + x().sql + ", " + x().sql + ")"
		case 2:
			sql = c + " IS NOT NULL"
		case 3:
			sql = "NOT " + c + " = " + x().sql
		case 4:
			sql = "(" + c + " = " + x().sql + " OR " + c + " = " + x().sql + ")"
		default:
			sql = c + " NOT BETWEEN " + x().sql + " AND " + x().sql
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
