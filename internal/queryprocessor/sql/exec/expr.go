package exec

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The executor checks an expression before it evaluates it. The check
// resolves the names of the columns, gives each part of the expression its
// type, and refuses an operator whose operands do not have the types that it
// takes. So a statement fails with the errors of its names and its types
// before it reads a row, whatever the data are. The evaluation of a checked
// expression fails only for its values, such as an overflow.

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

// expr is an expression after the check.
type expr struct {
	typ exprType
	// eval returns the value of the expression for the row row, which holds
	// the values of the columns of the scope, in the order of the scope.
	eval func(row []types.Value) (types.Value, error)
	// column is the position in the scope of the column that the expression
	// reads, when the expression is a column alone. It is -1 otherwise.
	column int
	// constant is true when the expression reads no column of the scope.
	constant bool
}

// scope holds the columns that the expressions of a statement can read: the
// columns of the table that the statement reads, or no column.
type scope struct {
	// rows is the table as the statement reads and writes it.
	rows access.Table
	// table is the definition of the table, or nil when the statement reads
	// no table.
	table *catalog.Table
	// name is the name of the table, with its namespace.
	name string
	// short is the name of the table without its namespace. The name of a
	// column in an error follows it.
	short string
	// qualifiers are the names that refer to the table in front of the name
	// of a column: the alias of the table, or else the name of the table, and
	// the name with the namespace.
	qualifiers [][]string
}

// tableScope returns the scope of the table t. from is the name that the
// statement writes, and alias is the name that AS gives, or nil.
func tableScope(t access.Table, from *syntax.ObjectName, alias *syntax.Ident) *scope {
	full := t.Name
	s := &scope{rows: t, table: t.Def, name: full, short: from.Name.Name}
	if alias != nil {
		s.qualifiers = [][]string{{alias.Name}}
		return s
	}
	ns, _, _ := strings.Cut(full, ".")
	s.qualifiers = [][]string{{from.Name.Name}, {ns, from.Name.Name}}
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

// literalKinds holds the kind of the value of each kind of literal that the
// executor builds. NULL has no kind.
var literalKinds = map[syntax.LiteralKind]types.Kind{
	syntax.LiteralInt:    types.Int64,
	syntax.LiteralString: types.String,
	syntax.LiteralBool:   types.Bool,
}

// compile checks the expression e in the scope sc, and returns it.
func (r *run) compile(e syntax.Expr, sc *scope) (*expr, error) {
	switch e := e.(type) {
	case *syntax.Literal:
		v, err := literal(e, false)
		if err != nil {
			return nil, err
		}
		return constant(v), nil
	case *syntax.Param:
		return constant(r.params[e.Index]), nil
	case *syntax.ColumnRef:
		pos, err := sc.resolve(e)
		if err != nil {
			return nil, err
		}
		return &expr{
			typ:    columnExprType(sc.table.Columns[pos].Type),
			eval:   func(row []types.Value) (types.Value, error) { return row[pos], nil },
			column: pos,
		}, nil
	case *syntax.Unary:
		return r.compileUnary(e, sc)
	case *syntax.Binary:
		return r.compileBinary(e, sc)
	case *syntax.Chain:
		return r.compileChain(e, sc)
	case *syntax.Fold:
		return r.compileFold(e, sc)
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

// constant returns the expression whose value is v.
func constant(v types.Value) *expr {
	return &expr{
		typ:      exprType{kind: v.Kind()},
		eval:     func([]types.Value) (types.Value, error) { return v, nil },
		column:   -1,
		constant: true,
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
func (r *run) compileUnary(e *syntax.Unary, sc *scope) (*expr, error) {
	if l, ok := e.X.(*syntax.Literal); ok && e.Op == syntax.OpNeg && l.Kind == syntax.LiteralInt {
		// The literal is read with its sign, so that the smallest INT64
		// can be written.
		v, err := literal(l, true)
		if err != nil {
			return nil, err
		}
		return constant(v), nil
	}
	x, err := r.compile(e.X, sc)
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
	return &expr{
		typ: exprType{kind: want, nullable: x.typ.nullable || x.typ.isNull()},
		eval: func(row []types.Value) (types.Value, error) {
			v, err := x.eval(row)
			if err != nil || v.IsNull() {
				return v, err
			}
			return op(v)
		},
		column:   -1,
		constant: x.constant,
	}, nil
}

// unaryName returns the name of the unary operator op in SQL.
func unaryName(op syntax.UnaryOp) string {
	if op == syntax.OpNot {
		return "NOT"
	}
	return "-"
}

// binaryNames holds the name in SQL of each binary operator that the
// executor runs.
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
// the executor does not run.
const notBuiltBinary = "this server runs only the binary operators +, -, =, !=, <, <=, >, and >="

// compileBinary checks the comparison e.
func (r *run) compileBinary(e *syntax.Binary, sc *scope) (*expr, error) {
	name, ok := binaryNames[e.Op]
	test := comparisons[e.Op]
	if !ok || test == nil {
		return nil, notBuilt(notBuiltBinary)
	}
	l, err := r.compile(e.L, sc)
	if err != nil {
		return nil, err
	}
	rt, err := r.compile(e.R, sc)
	if err != nil {
		return nil, err
	}
	if _, ok := commonKind(l.typ, rt.typ); !ok {
		return nil, mismatch(e.At, fmt.Sprintf("the operator %s has the operands of the types %s and %s", name, l.typ, rt.typ))
	}
	return &expr{
		typ: exprType{kind: types.Bool, nullable: l.typ.nullable || rt.typ.nullable || l.typ.isNull() || rt.typ.isNull()},
		eval: func(row []types.Value) (types.Value, error) {
			a, err := l.eval(row)
			if err != nil {
				return types.Value{}, err
			}
			b, err := rt.eval(row)
			if err != nil {
				return types.Value{}, err
			}
			if a.IsNull() || b.IsNull() {
				return types.Null(), nil
			}
			return types.BoolValue(test(compare(a, b))), nil
		},
		column:   -1,
		constant: l.constant && rt.constant,
	}, nil
}

// foldStep is a step of a Fold after the check.
type foldStep struct {
	at  int
	sub bool
	y   *expr
}

// compileFold checks a chain of operators of one level, such as a + b - c.
// It walks the steps with a loop, and the expression that it returns
// evaluates them with a loop, so that a long chain needs no deep stack. Each
// step takes the value so far and its operand, as in a left-deep tree of
// binary operators.
func (r *run) compileFold(e *syntax.Fold, sc *scope) (*expr, error) {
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
	first, err := r.compile(e.First, sc)
	if err != nil {
		return nil, err
	}
	typ, constant := first.typ, first.constant
	steps := make([]foldStep, len(e.Steps))
	for i, s := range e.Steps {
		y, err := r.compile(s.Y, sc)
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
		constant = constant && y.constant
		steps[i] = foldStep{at: s.At, sub: s.Op == syntax.OpSub, y: y}
	}
	return &expr{
		typ: typ,
		eval: func(row []types.Value) (types.Value, error) {
			v, err := first.eval(row)
			if err != nil {
				return types.Value{}, err
			}
			for _, s := range steps {
				w, err := s.y.eval(row)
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
		column:   -1,
		constant: constant,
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
// It is false when the operands have different kinds: the executor does not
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

// compare returns -1, 0, or 1 when a is less than, equal to, or greater
// than b. a and b have the same kind and are not NULL. STRING values compare
// as bytes, and FALSE is less than TRUE.
func compare(a, b types.Value) int {
	switch a.Kind() {
	case types.Int64:
		return cmpOrdered(a.AsInt64(), b.AsInt64())
	case types.String:
		return strings.Compare(a.AsString(), b.AsString())
	case types.Bool:
		return cmpBool(a.AsBool(), b.AsBool())
	}
	panic(fmt.Sprintf("exec: compare values of the kind %s", a.Kind()))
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
func (r *run) compileChain(e *syntax.Chain, sc *scope) (*expr, error) {
	if e.Op != syntax.OpAnd && e.Op != syntax.OpOr {
		return nil, notBuilt("this server does not run the operator ||")
	}
	stop, name := e.Op == syntax.OpOr, "AND"
	if stop {
		name = "OR"
	}
	terms := make([]*expr, len(e.Terms))
	nullable, constant := false, true
	for i, t := range e.Terms {
		x, err := r.compile(t, sc)
		if err != nil {
			return nil, err
		}
		if !x.typ.isNull() && x.typ.kind != types.Bool {
			return nil, mismatch(t.Pos(), fmt.Sprintf("the operator %s takes BOOL, and its operand %d has the type %s", name, i+1, x.typ))
		}
		nullable = nullable || x.typ.nullable || x.typ.isNull()
		constant = constant && x.constant
		terms[i] = x
	}
	return &expr{
		typ: exprType{kind: types.Bool, nullable: nullable},
		eval: func(row []types.Value) (types.Value, error) {
			unknown := false
			for _, x := range terms {
				v, err := x.eval(row)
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
		column:   -1,
		constant: constant,
	}, nil
}

// condition checks the expression e of a WHERE in the scope sc. Its type is
// BOOL.
func (r *run) condition(e syntax.Expr, sc *scope) (*expr, error) {
	x, err := r.compile(e, sc)
	if err != nil {
		return nil, err
	}
	if !x.typ.isNull() && x.typ.kind != types.Bool {
		return nil, mismatch(e.Pos(), fmt.Sprintf("WHERE takes a condition of the type BOOL, and the expression has the type %s", x.typ))
	}
	return x, nil
}

// holds reports whether the condition where is TRUE for the row row. FALSE
// and UNKNOWN do not hold. A nil where holds for every row.
func holds(where *expr, row []types.Value) (bool, error) {
	if where == nil {
		return true, nil
	}
	v, err := where.eval(row)
	if err != nil || v.IsNull() {
		return false, err
	}
	return v.AsBool(), nil
}

// assigned checks the expression e, whose value a statement writes to the
// column col of a table. sc is the scope of the expression.
func (r *run) assigned(e syntax.Expr, col catalog.Column, sc *scope) (*expr, error) {
	x, err := r.compile(e, sc)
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
