package bind

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// Bind checks each expression before the statement runs. The check resolves
// the names of the columns, gives each part of the expression its type, and
// refuses an operator whose operands do not have the types that it takes. So
// a statement fails with the errors of its names and its types before it
// reads a row, whatever the data are. The evaluation of a checked expression
// fails only for its values, such as an overflow.

// exprType is the type of an expression. The zero Kind is the type of NULL
// written alone: the literal NULL, or a parameter whose value is NULL. Such
// an expression takes the type of the other operand.
type exprType struct {
	kind     types.Kind
	nullable bool
}

// isNull reports whether t is the type of NULL written alone.
func (t exprType) isNull() bool { return t.kind == 0 }

// String returns the name of t in SQL.
func (t exprType) String() string {
	if t.isNull() {
		return "NULL"
	}
	return types.Type{Kind: t.kind, Nullable: t.nullable}.String()
}

// columnExprType returns the type of an expression that reads a column of
// the type t.
func columnExprType(t types.Type) exprType {
	return exprType{kind: t.Kind, nullable: t.Nullable}
}

// Form is the form of an expression that the planner looks into.
type Form uint8

// The forms of the expressions.
const (
	// FormOther is every form that the planner does not look into.
	FormOther Form = iota
	// FormCompare is a comparison: Args[0] Op Args[1].
	FormCompare
	// FormAnd is AND of the terms Args.
	FormAnd
)

// Expr is an expression after bind. It holds no value of a parameter: Eval
// takes them.
type Expr struct {
	typ exprType
	// Column is the position in the row of the column that the expression
	// reads, when the expression is a column alone. It is -1 otherwise.
	Column int
	// Constant is true when the expression reads no column.
	Constant bool
	// Form is the form of the expression. Op is the operator of a
	// comparison, and Args are the operands of a comparison and the terms of
	// AND.
	Form Form
	Op   syntax.BinaryOp
	Args []*Expr
	eval func(row, params []types.Value) (types.Value, error)
}

// Eval returns the value of x for the row row, which holds the values of the
// columns of the table of the statement in the order of its columns, and
// the values params of the parameters. An expression that reads no column
// takes a nil row.
func (x *Expr) Eval(row, params []types.Value) (types.Value, error) { return x.eval(row, params) }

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

// literalKinds holds the kind of the value of each kind of literal that this
// server builds. NULL has no kind.
var literalKinds = map[syntax.LiteralKind]types.Kind{
	syntax.LiteralInt:    types.Int64,
	syntax.LiteralString: types.String,
	syntax.LiteralBool:   types.Bool,
}

// compile checks the expression e in the scope sc, and returns it.
func (b *binder) compile(e syntax.Expr, sc *scope) (*Expr, error) {
	switch e := e.(type) {
	case *syntax.Literal:
		v, err := literal(e, false)
		if err != nil {
			return nil, err
		}
		return constant(v), nil
	case *syntax.Param:
		i := e.Index
		return &Expr{
			typ:      exprType{kind: b.params[i]},
			eval:     func(_, params []types.Value) (types.Value, error) { return params[i], nil },
			Column:   -1,
			Constant: true,
		}, nil
	case *syntax.ColumnRef:
		pos, err := sc.resolve(e)
		if err != nil {
			return nil, err
		}
		return column(pos, sc.table.Columns[pos].Type), nil
	case *syntax.Unary:
		return b.compileUnary(e, sc)
	case *syntax.Binary:
		return b.compileBinary(e, sc)
	case *syntax.Chain:
		return b.compileChain(e, sc)
	case *syntax.Fold:
		return b.compileFold(e, sc)
	case *syntax.TypedLiteral:
		return nil, notBuilt("this server does not build the literals of the types other than INT64, STRING, and BOOL")
	case *syntax.Call:
		return nil, notBuilt("this server does not run functions")
	case *syntax.IsNull, *syntax.Between, *syntax.In, *syntax.Like:
		return nil, notBuilt("this server does not run IS NULL, BETWEEN, IN, and LIKE")
	case *syntax.Case:
		return nil, notBuilt("this server does not run CASE")
	case *syntax.Cast:
		return nil, notBuilt("this server does not run CAST")
	case *syntax.Exists, *syntax.Subquery:
		return nil, notBuilt("this server does not run subqueries")
	case *syntax.ArrayLit:
		return nil, notBuilt("this server does not build arrays")
	}
	return nil, notBuilt(fmt.Sprintf("this server does not run the expression %T", e))
}

// constant returns the expression whose value is v. v is the value of a
// literal, which the text of the statement gives, or the value that an
// INSERT fills in a column that it does not name.
func constant(v types.Value) *Expr {
	return &Expr{
		typ:      exprType{kind: v.Kind()},
		eval:     func(_, _ []types.Value) (types.Value, error) { return v, nil },
		Column:   -1,
		Constant: true,
	}
}

// column returns the expression that reads the column at the position pos,
// whose type is t.
func column(pos int, t types.Type) *Expr {
	return &Expr{
		typ:    columnExprType(t),
		eval:   func(row, _ []types.Value) (types.Value, error) { return row[pos], nil },
		Column: pos,
	}
}

// literal returns the value of the literal l. negative is true when the
// literal follows a unary '-', so that the value is the negative of the
// number that the literal writes.
func literal(l *syntax.Literal, negative bool) (types.Value, error) {
	if l.Kind == syntax.LiteralNull {
		return types.Null(), nil
	}
	kind, ok := literalKinds[l.Kind]
	if !ok {
		return types.Value{}, notBuilt("this server builds only the literals of INT64, STRING, BOOL, and NULL")
	}
	switch kind {
	case types.Int64:
		text := l.Text
		if negative {
			text = "-" + text
		}
		v, err := strconv.ParseInt(text, 10, 64)
		if errors.Is(err, strconv.ErrRange) {
			return types.Value{}, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the integer literal at the offset %d is out of the range of INT64", l.At))
		}
		if err != nil {
			return types.Value{}, fmt.Errorf("read the integer literal at the offset %d: %w", l.At, err)
		}
		return types.Int64Value(v), nil
	case types.String:
		return types.StringValue(l.Text), nil
	case types.Bool:
		return types.BoolValue(l.Text == "TRUE"), nil
	}
	return types.Value{}, fmt.Errorf("the literal at the offset %d has the kind %s, which has no value", l.At, kind)
}

// compileUnary checks the unary operator e.
func (b *binder) compileUnary(e *syntax.Unary, sc *scope) (*Expr, error) {
	if l, ok := e.X.(*syntax.Literal); ok && e.Op == syntax.OpNeg && l.Kind == syntax.LiteralInt {
		// The literal is read with its sign, so that the smallest INT64
		// can be written.
		v, err := literal(l, true)
		if err != nil {
			return nil, err
		}
		return constant(v), nil
	}
	x, err := b.compile(e.X, sc)
	if err != nil {
		return nil, err
	}
	var want types.Kind
	var op func(types.Value) (types.Value, error)
	switch e.Op {
	case syntax.OpNeg:
		want = types.Int64
		op = func(v types.Value) (types.Value, error) {
			if v.AsInt64() == math.MinInt64 {
				return types.Value{}, outOfRange(e.At, "-")
			}
			return types.Int64Value(-v.AsInt64()), nil
		}
	case syntax.OpNot:
		want = types.Bool
		op = func(v types.Value) (types.Value, error) { return types.BoolValue(!v.AsBool()), nil }
	default:
		return nil, notBuilt("this server does not run the unary operator")
	}
	if !x.typ.isNull() && x.typ.kind != want {
		return nil, mismatch(e.At, fmt.Sprintf("the operator %s takes %s, and its operand has the type %s", unaryName(e.Op), want, x.typ))
	}
	return &Expr{
		typ: exprType{kind: want, nullable: x.typ.nullable || x.typ.isNull()},
		eval: func(row, params []types.Value) (types.Value, error) {
			v, err := x.eval(row, params)
			if err != nil || v.IsNull() {
				return v, err
			}
			return op(v)
		},
		Column:   -1,
		Constant: x.Constant,
	}, nil
}

// unaryName returns the name of the unary operator op in SQL.
func unaryName(op syntax.UnaryOp) string {
	if op == syntax.OpNot {
		return "NOT"
	}
	return "-"
}

// binaryNames holds the name in SQL of each binary operator that this
// server runs.
var binaryNames = map[syntax.BinaryOp]string{
	syntax.OpAdd: "+",
	syntax.OpSub: "-",
	syntax.OpEq:  "=",
	syntax.OpNe:  "!=",
	syntax.OpLt:  "<",
	syntax.OpLe:  "<=",
	syntax.OpGt:  ">",
	syntax.OpGe:  ">=",
}

// notBuiltBinary is the message of UNIMPLEMENTED for a binary operator that
// this server does not run.
const notBuiltBinary = "this server runs only the binary operators +, -, =, !=, <, <=, >, and >="

// compileBinary checks the comparison e.
func (b *binder) compileBinary(e *syntax.Binary, sc *scope) (*Expr, error) {
	name, ok := binaryNames[e.Op]
	test := comparisons[e.Op]
	if !ok || test == nil {
		return nil, notBuilt(notBuiltBinary)
	}
	l, err := b.compile(e.L, sc)
	if err != nil {
		return nil, err
	}
	rt, err := b.compile(e.R, sc)
	if err != nil {
		return nil, err
	}
	if _, ok := commonKind(l.typ, rt.typ); !ok {
		return nil, mismatch(e.At, fmt.Sprintf("the operator %s has the operands of the types %s and %s", name, l.typ, rt.typ))
	}
	return &Expr{
		typ: exprType{kind: types.Bool, nullable: l.typ.nullable || rt.typ.nullable || l.typ.isNull() || rt.typ.isNull()},
		eval: func(row, params []types.Value) (types.Value, error) {
			a, err := l.eval(row, params)
			if err != nil {
				return types.Value{}, err
			}
			b, err := rt.eval(row, params)
			if err != nil {
				return types.Value{}, err
			}
			if a.IsNull() || b.IsNull() {
				return types.Null(), nil
			}
			return types.BoolValue(test(Compare(a, b))), nil
		},
		Column:   -1,
		Constant: l.Constant && rt.Constant,
		Form:     FormCompare,
		Op:       e.Op,
		Args:     []*Expr{l, rt},
	}, nil
}

// foldStep is a step of a Fold after the check.
type foldStep struct {
	at  int
	sub bool
	y   *Expr
}

// compileFold checks a chain of operators of one level, such as a + b - c.
// It walks the steps with a loop, and the expression that it returns
// evaluates them with a loop, so that a long chain needs no deep stack. Each
// step takes the value so far and its operand, as in a left-deep tree of
// binary operators.
func (b *binder) compileFold(e *syntax.Fold, sc *scope) (*Expr, error) {
	// The last step is the outermost operator of the chain, so its error
	// comes first.
	for i := len(e.Steps) - 1; i >= 0; i-- {
		switch op := e.Steps[i].Op; {
		case op == syntax.OpIndex:
			return nil, notBuilt("this server does not build arrays")
		case op != syntax.OpAdd && op != syntax.OpSub:
			return nil, notBuilt(notBuiltBinary)
		}
	}
	first, err := b.compile(e.First, sc)
	if err != nil {
		return nil, err
	}
	typ, constant := first.typ, first.Constant
	steps := make([]foldStep, len(e.Steps))
	for i, s := range e.Steps {
		y, err := b.compile(s.Y, sc)
		if err != nil {
			return nil, err
		}
		name := binaryNames[s.Op]
		operand, ok := commonKind(typ, y.typ)
		if !ok {
			return nil, mismatch(s.At, fmt.Sprintf("the operator %s has the operands of the types %s and %s", name, typ, y.typ))
		}
		if operand != 0 && operand != types.Int64 {
			return nil, mismatch(s.At, fmt.Sprintf("the operator %s takes INT64, and its operands have the type %s", name, operand))
		}
		typ = exprType{kind: types.Int64, nullable: typ.nullable || y.typ.nullable || typ.isNull() || y.typ.isNull()}
		constant = constant && y.Constant
		steps[i] = foldStep{at: s.At, sub: s.Op == syntax.OpSub, y: y}
	}
	return &Expr{
		typ: typ,
		eval: func(row, params []types.Value) (types.Value, error) {
			v, err := first.eval(row, params)
			if err != nil {
				return types.Value{}, err
			}
			for _, s := range steps {
				w, err := s.y.eval(row, params)
				if err != nil {
					return types.Value{}, err
				}
				if v.IsNull() || w.IsNull() {
					v = types.Null()
					continue
				}
				if v, err = addInt64(v.AsInt64(), w.AsInt64(), s.sub, s.at); err != nil {
					return types.Value{}, err
				}
			}
			return v, nil
		},
		Column:   -1,
		Constant: constant,
	}, nil
}

// addInt64 returns x + y, or x - y when sub is true. It returns
// VALUE_OUT_OF_RANGE for a result out of the range of INT64. at is the
// offset of the operator.
func addInt64(x, y int64, sub bool, at int) (types.Value, error) {
	if sub {
		if (y > 0 && x < math.MinInt64+y) || (y < 0 && x > math.MaxInt64+y) {
			return types.Value{}, outOfRange(at, "-")
		}
		return types.Int64Value(x - y), nil
	}
	if (y > 0 && x > math.MaxInt64-y) || (y < 0 && x < math.MinInt64-y) {
		return types.Value{}, outOfRange(at, "+")
	}
	return types.Int64Value(x + y), nil
}

// comparisons holds the test of each comparison on the result of compare.
var comparisons = map[syntax.BinaryOp]func(c int) bool{
	syntax.OpEq: func(c int) bool { return c == 0 },
	syntax.OpNe: func(c int) bool { return c != 0 },
	syntax.OpLt: func(c int) bool { return c < 0 },
	syntax.OpLe: func(c int) bool { return c <= 0 },
	syntax.OpGt: func(c int) bool { return c > 0 },
	syntax.OpGe: func(c int) bool { return c >= 0 },
}

// commonKind returns the kind of the values that an operator with operands
// of the types a and b takes. It is the zero Kind when both are NULL alone.
// It is false when the operands have different kinds: this server does not
// convert a value to another type.
func commonKind(a, b exprType) (types.Kind, bool) {
	switch {
	case a.isNull():
		return b.kind, true
	case b.isNull(), a.kind == b.kind:
		return a.kind, true
	}
	return 0, false
}

// Compare returns -1, 0, or 1 when a is less than, equal to, or greater
// than b. a and b have the same kind and are not NULL. STRING values compare
// as bytes, and FALSE is less than TRUE.
func Compare(a, b types.Value) int {
	switch a.Kind() {
	case types.Int64:
		return cmpOrdered(a.AsInt64(), b.AsInt64())
	case types.String:
		return strings.Compare(a.AsString(), b.AsString())
	case types.Bool:
		return cmpBool(a.AsBool(), b.AsBool())
	}
	panic(fmt.Sprintf("bind: compare values of the kind %s", a.Kind()))
}

func cmpOrdered(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

// compileChain checks AND and OR. Each operand is a BOOL. The operands are
// evaluated from left to right, and an operand that decides the result
// stops the evaluation: FALSE for AND, and TRUE for OR. NULL is UNKNOWN, in
// the three-valued logic of SQL.
func (b *binder) compileChain(e *syntax.Chain, sc *scope) (*Expr, error) {
	if e.Op != syntax.OpAnd && e.Op != syntax.OpOr {
		return nil, notBuilt("this server does not run the operator ||")
	}
	stop, name := e.Op == syntax.OpOr, "AND"
	if stop {
		name = "OR"
	}
	terms := make([]*Expr, len(e.Terms))
	nullable, constant := false, true
	for i, t := range e.Terms {
		x, err := b.compile(t, sc)
		if err != nil {
			return nil, err
		}
		if !x.typ.isNull() && x.typ.kind != types.Bool {
			return nil, mismatch(t.Pos(), fmt.Sprintf("the operator %s takes BOOL, and its operand %d has the type %s", name, i+1, x.typ))
		}
		nullable = nullable || x.typ.nullable || x.typ.isNull()
		constant = constant && x.Constant
		terms[i] = x
	}
	form := FormOther
	if !stop {
		form = FormAnd
	}
	return &Expr{
		typ: exprType{kind: types.Bool, nullable: nullable},
		eval: func(row, params []types.Value) (types.Value, error) {
			unknown := false
			for _, x := range terms {
				v, err := x.eval(row, params)
				if err != nil {
					return types.Value{}, err
				}
				if v.IsNull() {
					unknown = true
					continue
				}
				if v.AsBool() == stop {
					return v, nil
				}
			}
			if unknown {
				return types.Null(), nil
			}
			return types.BoolValue(!stop), nil
		},
		Column:   -1,
		Constant: constant,
		Form:     form,
		Args:     terms,
	}, nil
}

// condition checks the expression e of a WHERE in the scope sc. Its type is
// BOOL.
func (b *binder) condition(e syntax.Expr, sc *scope) (*Expr, error) {
	x, err := b.compile(e, sc)
	if err != nil {
		return nil, err
	}
	if !x.typ.isNull() && x.typ.kind != types.Bool {
		return nil, mismatch(e.Pos(), fmt.Sprintf("WHERE takes a condition of the type BOOL, and the expression has the type %s", x.typ))
	}
	return x, nil
}

// assigned checks the expression e, whose value a statement writes to the
// column col of a table. sc is the scope of the expression.
func (b *binder) assigned(e syntax.Expr, col catalog.Column, sc *scope) (*Expr, error) {
	x, err := b.compile(e, sc)
	if err != nil {
		return nil, err
	}
	if !x.typ.isNull() && x.typ.kind != col.Type.Kind {
		return nil, mismatch(e.Pos(), fmt.Sprintf("the expression has the type %s, and the column %s has the type %s", x.typ, col.Name, col.Type))
	}
	return x, nil
}

// mismatch returns the TYPE_MISMATCH error at the offset at of the
// statement.
func mismatch(at int, msg string) error {
	//msgcheck:allow the callers build the message from positions and the names of types; the offset is a number
	return dberr.New(reasons.TypeMismatch, msg, dberr.Field(reasons.MetadataSqlOffset, strconv.Itoa(at)))
}

// outOfRange returns the VALUE_OUT_OF_RANGE error of the operator op at the
// offset at, whose result is out of the range of INT64.
func outOfRange(at int, op string) error {
	//msgcheck:allow op is the name of an operator, a constant of the callers
	return dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the result of the operator %s at the offset %d is out of the range of INT64", op, at))
}
