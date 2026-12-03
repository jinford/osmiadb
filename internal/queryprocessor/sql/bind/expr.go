package bind

import (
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

// The type of an expression is a types.Type. The zero Type is the type of
// NULL written alone: the literal NULL, or a parameter whose value is NULL.
// Such an expression takes the type of the other operand. The type of a
// parameter is the type that its value gives, from types.TypeOf, and can
// have parts without a type: where the expression takes the place of a
// column, it takes the type of the column.

// isNull reports whether t is the type of NULL written alone.
func isNull(t types.Type) bool { return t.Kind() == 0 }

// scalar returns the type of the kind k, which has no argument, as Nullable
// when nullable is true.
func scalar(k types.Kind, nullable bool) types.Type {
	t := types.Of(k)
	if nullable {
		// A type of a kind without arguments can be Nullable.
		t, _ = types.NullableOf(t)
	}
	return t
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
	typ types.Type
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

// compile checks the expression e in the scope sc, where its place expects
// no type, and returns it.
func (b *binder) compile(e syntax.Expr, sc *scope) (*Expr, error) {
	return b.compileAs(e, sc, expect{})
}

// compileAs checks the expression e in the scope sc, where its place
// expects want, and returns it. Only a literal takes the type that want
// expects.
func (b *binder) compileAs(e syntax.Expr, sc *scope, want expect) (*Expr, error) {
	switch e := e.(type) {
	case *syntax.Literal:
		return literal(e, false, want)
	case *syntax.TypedLiteral:
		return textLiteral(e.At, e.Text, typedLiterals[e.Type], want)
	case *syntax.ArrayLit:
		return b.compileArray(e, sc, want)
	case *syntax.StructLit:
		return b.compileStruct(e, sc, want)
	case *syntax.MapLit:
		return b.compileMap(e, sc, want)
	case *syntax.Unary:
		if l, ok := negativeNumber(e); ok {
			// The literal is read with its sign, so that the smallest INT64
			// can be written.
			return literal(l, true, want)
		}
		return b.compileUnary(e, sc)
	case *syntax.Cast:
		return b.compileCast(e, sc)
	case *syntax.Param:
		i := e.Index
		return &Expr{
			typ:      b.params[i],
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
	case *syntax.Binary:
		return b.compileBinary(e, sc)
	case *syntax.Chain:
		return b.compileChain(e, sc)
	case *syntax.Fold:
		return b.compileFold(e, sc)
	case *syntax.Call:
		return nil, notBuilt("this server does not run functions")
	case *syntax.IsNull:
		return b.compileIsNull(e, sc)
	case *syntax.Between, *syntax.In, *syntax.Like:
		return nil, notBuilt("this server does not run BETWEEN, IN, and LIKE")
	case *syntax.Case:
		return nil, notBuilt("this server does not run CASE")
	case *syntax.Exists, *syntax.Subquery:
		return nil, notBuilt("this server does not run subqueries")
	}
	return nil, notBuilt(fmt.Sprintf("this server does not run the expression %T", e))
}

// constant returns the expression whose value is v. v is the value of a
// literal, which the text of the statement gives, or the value that an
// INSERT fills in a column that it does not name: NULL, or a value of a kind
// without arguments.
func constant(v types.Value) *Expr {
	var t types.Type
	if !v.IsNull() {
		t = types.Of(v.Kind())
	}
	return &Expr{
		typ:      t,
		eval:     func(_, _ []types.Value) (types.Value, error) { return v, nil },
		Column:   -1,
		Constant: true,
	}
}

// column returns the expression that reads the column at the position pos,
// whose type is t.
func column(pos int, t types.Type) *Expr {
	return &Expr{
		typ:    t,
		eval:   func(row, _ []types.Value) (types.Value, error) { return row[pos], nil },
		Column: pos,
	}
}

// compileUnary checks the unary operator e.
func (b *binder) compileUnary(e *syntax.Unary, sc *scope) (*Expr, error) {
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
	if !isNull(x.typ) && x.typ.Kind() != want {
		return nil, mismatch(e.At, fmt.Sprintf("the operator %s takes %s, and its operand has the type %s", unaryName(e.Op), want, x.typ))
	}
	return &Expr{
		typ: scalar(want, x.typ.Nullable() || isNull(x.typ)),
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
	syntax.OpAdd:         "+",
	syntax.OpSub:         "-",
	syntax.OpEq:          "=",
	syntax.OpNe:          "!=",
	syntax.OpLt:          "<",
	syntax.OpLe:          "<=",
	syntax.OpGt:          ">",
	syntax.OpGe:          ">=",
	syntax.OpDistinct:    "IS DISTINCT FROM",
	syntax.OpNotDistinct: "IS NOT DISTINCT FROM",
}

// notBuiltBinary is the message of UNIMPLEMENTED for a binary operator that
// this server does not run.
const notBuiltBinary = "this server runs only the binary operators +, -, =, !=, <, <=, >, >=, IS DISTINCT FROM, and IS NOT DISTINCT FROM"

// compileBinary checks the comparison e.
func (b *binder) compileBinary(e *syntax.Binary, sc *scope) (*Expr, error) {
	name, ok := binaryNames[e.Op]
	test := comparisons[e.Op]
	if !ok || test == nil {
		return nil, notBuilt(notBuiltBinary)
	}
	l, rt, err := b.operands(e.L, e.R, sc)
	if err != nil {
		return nil, err
	}
	if err := comparable(e, name, l.typ, rt.typ); err != nil {
		return nil, err
	}
	distinct := e.Op == syntax.OpDistinct || e.Op == syntax.OpNotDistinct
	return &Expr{
		typ: scalar(types.Bool, !distinct && (holdsNull(l.typ) || holdsNull(rt.typ))),
		eval: func(row, params []types.Value) (types.Value, error) {
			a, err := l.eval(row, params)
			if err != nil {
				return types.Value{}, err
			}
			b, err := rt.eval(row, params)
			if err != nil {
				return types.Value{}, err
			}
			return truthValue(test(a, b)), nil
		},
		Column:   -1,
		Constant: l.Constant && rt.Constant,
		Form:     FormCompare,
		Op:       e.Op,
		Args:     []*Expr{l, rt},
	}, nil
}

// operands checks the operands l and r of a comparison in the scope sc. The
// operand of the lower rank is checked first, and the other expects its
// type, unless both are literals that take their types from their place.
func (b *binder) operands(l, r syntax.Expr, sc *scope) (*Expr, *Expr, error) {
	if rank(r) < rank(l) {
		y, x, err := b.ordered(r, l, sc)
		return x, y, err
	}
	return b.ordered(l, r, sc)
}

// ordered checks first, and then second, which expects the type of first
// unless first takes its type from its place.
func (b *binder) ordered(first, second syntax.Expr, sc *scope) (*Expr, *Expr, error) {
	x, err := b.compile(first, sc)
	if err != nil {
		return nil, nil, err
	}
	var want expect
	if rank(first) != takesAll {
		want = expect{t: x.typ, compare: true}
	}
	y, err := b.compileAs(second, sc, want)
	return x, y, err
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
		for _, operand := range []types.Type{typ, y.typ} {
			if !isNull(operand) && operand.Kind() != types.Int64 {
				return nil, mismatch(s.At, fmt.Sprintf("the operator %s takes INT64, and its operands have the types %s and %s", name, typ, y.typ))
			}
		}
		typ = scalar(types.Int64, typ.Nullable() || y.typ.Nullable() || isNull(typ) || isNull(y.typ))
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

// comparisons holds the result of each comparison of the values a and b in
// the three-valued logic. = and != compare values of every type: NULL
// inside an Array, a Struct, or a Map counts as types.Eq says. The order
// comparisons take values of the types with an order, and give UNKNOWN for
// NULL. IS [NOT] DISTINCT FROM is never UNKNOWN: NULL is the same as NULL,
// also inside the values.
var comparisons = map[syntax.BinaryOp]func(a, b types.Value) types.Truth{
	syntax.OpEq:          types.Eq,
	syntax.OpNe:          func(a, b types.Value) types.Truth { return not(types.Eq(a, b)) },
	syntax.OpLt:          order(func(c int) bool { return c < 0 }),
	syntax.OpLe:          order(func(c int) bool { return c <= 0 }),
	syntax.OpGt:          order(func(c int) bool { return c > 0 }),
	syntax.OpGe:          order(func(c int) bool { return c >= 0 }),
	syntax.OpDistinct:    func(a, b types.Value) types.Truth { return truth(!types.Equal(a, b)) },
	syntax.OpNotDistinct: func(a, b types.Value) types.Truth { return truth(types.Equal(a, b)) },
}

// order returns the comparison that takes the result of types.Compare to
// test, and gives UNKNOWN for NULL.
func order(test func(c int) bool) func(a, b types.Value) types.Truth {
	return func(a, b types.Value) types.Truth {
		if a.IsNull() || b.IsNull() {
			return types.Unknown
		}
		return truth(test(types.Compare(a, b)))
	}
}

// truth returns TRUE for true, and FALSE for false.
func truth(b bool) types.Truth {
	if b {
		return types.True
	}
	return types.False
}

// not returns NOT t in the three-valued logic.
func not(t types.Truth) types.Truth {
	switch t {
	case types.True:
		return types.False
	case types.False:
		return types.True
	case types.Unknown:
	}
	return types.Unknown
}

// truthValue returns t as a value of BOOL: NULL for UNKNOWN.
func truthValue(t types.Truth) types.Value {
	if t == types.Unknown {
		return types.Null()
	}
	return types.BoolValue(t == types.True)
}

// holdsNull reports whether a value of the type t can be NULL, or hold NULL
// in an element, a field, or a value of a Map. NULL alone, and a part
// without a type, can.
func holdsNull(t types.Type) bool {
	if t.Nullable() {
		return true
	}
	// The other kinds have no part.
	//exhaustive:ignore
	switch t.Kind() {
	case 0:
		return true
	case types.Array:
		return holdsNull(t.Elem())
	case types.Map:
		return holdsNull(t.Value())
	case types.Struct:
		for _, f := range t.Fields() {
			if holdsNull(f.Type) {
				return true
			}
		}
	}
	return false
}

// comparable checks that the comparison e, whose operator has the name
// name, can compare values of the types a and b, as alike says, or NULL
// alone. It fails with TYPE_MISMATCH for types that are not alike, and for
// a type without an order and an operator other than =, !=, and IS [NOT]
// DISTINCT FROM.
func comparable(e *syntax.Binary, name string, a, b types.Type) error {
	switch {
	case isNull(a) || isNull(b):
		return nil
	case !alike(a, b):
		return mismatch(e.At, fmt.Sprintf("the operator %s has the operands of the types %s and %s", name, a, b))
	case a.Kind().Ordered():
		return nil
	}
	switch e.Op {
	case syntax.OpEq, syntax.OpNe, syntax.OpDistinct, syntax.OpNotDistinct:
		return nil
	case syntax.OpAdd, syntax.OpSub, syntax.OpMul, syntax.OpDiv, syntax.OpMod, syntax.OpLt, syntax.OpLe, syntax.OpGt, syntax.OpGe,
		syntax.OpJSON, syntax.OpJSONText, syntax.OpIndex:
	}
	return mismatch(e.At, fmt.Sprintf("the operator %s takes values of a type with an order, and its operands have the type %s", name, a.Kind()))
}

// alike reports whether a comparison takes values of the types a and b:
// types of one kind, whose parts are alike. Two Structs have the same names
// of their fields in the same order. Nullable and the arguments of DECIMAL
// and TIMESTAMP do not count, at any level: a value does not depend on them.
// A part without a type, of a parameter, is alike any type, and a field of
// a Struct of a parameter has no name, so it takes the name of the other
// field.
func alike(a, b types.Type) bool {
	switch {
	case a.Kind() == 0 || b.Kind() == 0:
		return true
	case a.Kind() != b.Kind():
		return false
	}
	// The other kinds have no part.
	//exhaustive:ignore
	switch a.Kind() {
	case types.Array:
		return alike(a.Elem(), b.Elem())
	case types.Map:
		return alike(a.Key(), b.Key()) && alike(a.Value(), b.Value())
	case types.Struct:
		af, bf := a.Fields(), b.Fields()
		if len(af) != len(bf) {
			return false
		}
		for i := range af {
			if af[i].Name != "" && bf[i].Name != "" && af[i].Name != bf[i].Name || !alike(af[i].Type, bf[i].Type) {
				return false
			}
		}
	}
	return true
}

// compileIsNull checks X IS [NOT] NULL. It takes a value of any type, and
// looks only at the value as a whole: a Struct whose fields are NULL is not
// NULL. Its result is never NULL.
func (b *binder) compileIsNull(e *syntax.IsNull, sc *scope) (*Expr, error) {
	x, err := b.compile(e.X, sc)
	if err != nil {
		return nil, err
	}
	return &Expr{
		typ: types.Of(types.Bool),
		eval: func(row, params []types.Value) (types.Value, error) {
			v, err := x.eval(row, params)
			if err != nil {
				return types.Value{}, err
			}
			return types.BoolValue(v.IsNull() != e.Not), nil
		},
		Column:   -1,
		Constant: x.Constant,
	}, nil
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
		if !isNull(x.typ) && x.typ.Kind() != types.Bool {
			return nil, mismatch(t.Pos(), fmt.Sprintf("the operator %s takes BOOL, and its operand %d has the type %s", name, i+1, x.typ))
		}
		nullable = nullable || x.typ.Nullable() || isNull(x.typ)
		constant = constant && x.Constant
		terms[i] = x
	}
	form := FormOther
	if !stop {
		form = FormAnd
	}
	return &Expr{
		typ: scalar(types.Bool, nullable),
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
	if !isNull(x.typ) && x.typ.Kind() != types.Bool {
		return nil, mismatch(e.Pos(), fmt.Sprintf("WHERE takes a condition of the type BOOL, and the expression has the type %s", x.typ))
	}
	return x, nil
}

// assigned checks the expression e, whose value a statement writes to the
// column col of a table. sc is the scope of the expression.
func (b *binder) assigned(e syntax.Expr, col catalog.Column, sc *scope) (*Expr, error) {
	x, err := b.compileAs(e, sc, expect{t: col.Type})
	if err != nil {
		return nil, err
	}
	if !col.Type.Accepts(x.typ) {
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
