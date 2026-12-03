package bind

import (
	"fmt"
	"math"
	"math/bits"
	"strconv"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/timeval"
)

// The arithmetic: the unary '-', the operators +, -, *, /, and %, and the
// numeric functions abs, round, and round_half_even.
//
// A binary operator takes the forms of arithTable: a form is the kinds of
// the two operands, in their order, with the type of the result and the
// computation of its value. A pair of kinds that has no form fails with
// TYPE_MISMATCH, also the operands of a form in the other order, such as
// INTERVAL + TIMESTAMP. A numeric type takes the four operators with
// operands of its own kind, and % on INT64 and UINT64. The times take the
// forms with an INTERVAL. An operation never converts a value to another
// type.
//
// An operator gives NULL when an operand is NULL. NULL alone takes the type
// of the other operand, where the operator takes two operands of that type,
// and otherwise the type that the form of the other operand takes: in
// TIMESTAMP + NULL, NULL is an INTERVAL. NULL op NULL is NULL alone.
//
// A numeric literal next to an operand of a numeric type takes its type, as
// arithExpect says, also when the literal is the first operand, as in
// 2 * qty. Two literals keep the types of their forms. A string literal
// takes no type there: the times take typed literals.
//
// The value of a step that the type of its result does not hold fails with
// VALUE_OUT_OF_RANGE: an integer out of its range, a FLOAT64 that would be
// infinite, a time out of its range, and a DECIMAL with more digits than its
// type. A division or % by 0 fails with DIVISION_BY_ZERO.

func init() {
	register(
		function{name: "abs", compile: compileAbs},
		function{name: "round", compile: compileRound("round", decimal.Decimal.Round)},
		function{name: "round_half_even", compile: compileRound("round_half_even", decimal.Decimal.RoundHalfEven)},
	)
}

// arithKey is the operator of a form and the kinds of its operands.
type arithKey struct {
	op   syntax.BinaryOp
	x, y types.Kind
}

// arithForm is a form of a binary arithmetic operator.
type arithForm struct {
	arithKey
	// result returns the type of the result from the types of the
	// operands, neither of them Nullable.
	result func(x, y types.Type) types.Type
	// apply returns the result of the values v and w of the operands,
	// neither of them NULL, as a value of the type t of the result.
	apply func(v, w types.Value, t types.Type) (types.Value, fault)
}

// fault is a failure of the value of an operation, which the expression
// returns as the error of the operator or the function.
type fault uint8

const (
	noFault fault = iota
	// outside is a result that the type of the result does not hold.
	outside
	// byZero is a division by 0.
	byZero
	// partDay is an INTERVAL that DATE + or - takes, and that is not a whole
	// number of days.
	partDay
)

// site is an operator or a function of arithmetic in the text of a
// statement, for the errors of its values: what it is, its offset, and the
// type of its result.
type site struct {
	what string
	at   int
	typ  types.Type
}

// err returns the error of the fault f at s.
func (s site) err(f fault) error {
	switch f {
	case byZero:
		//msgcheck:allow what names an operator or a function of the DB, and the offset is a number
		return dberr.New(reasons.DivisionByZero, fmt.Sprintf("%s at the offset %d divides by 0", s.what, s.at))
	case partDay:
		//msgcheck:allow what names an operator of the DB, and the offset is a number
		return dberr.New(reasons.InvalidValue, fmt.Sprintf("%s at the offset %d takes an INTERVAL that is not a whole number of days; a DATE moves by whole days", s.what, s.at))
	case noFault, outside:
	}
	//msgcheck:allow what names an operator or a function of the DB, the offset is a number, and typ is the name of a type
	return dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the result of %s at the offset %d is out of the range of %s", s.what, s.at, s.typ))
}

// arithNames holds the name in SQL of each arithmetic operator.
var arithNames = map[syntax.BinaryOp]string{
	syntax.OpAdd: "+",
	syntax.OpSub: "-",
	syntax.OpMul: "*",
	syntax.OpDiv: "/",
	syntax.OpMod: "%",
}

// arithTable holds each form of the binary arithmetic operators.
var arithTable = func() []arithForm {
	var forms []arithForm
	add := func(op syntax.BinaryOp, x, y types.Kind, result func(x, y types.Type) types.Type, apply func(v, w types.Value, t types.Type) (types.Value, fault)) {
		forms = append(forms, arithForm{arithKey{op, x, y}, result, apply})
	}
	for op, f := range map[syntax.BinaryOp]func(x, y int64) (int64, fault){
		syntax.OpAdd: addInt64, syntax.OpSub: subInt64, syntax.OpMul: mulInt64, syntax.OpDiv: divInt64, syntax.OpMod: modInt64,
	} {
		add(op, types.Int64, types.Int64, firstType, func(v, w types.Value, _ types.Type) (types.Value, fault) {
			r, f := f(v.AsInt64(), w.AsInt64())
			return types.Int64Value(r), f
		})
	}
	for op, f := range map[syntax.BinaryOp]func(x, y uint64) (uint64, fault){
		syntax.OpAdd: addUint64, syntax.OpSub: subUint64, syntax.OpMul: mulUint64, syntax.OpDiv: divUint64, syntax.OpMod: modUint64,
	} {
		add(op, types.Uint64, types.Uint64, firstType, func(v, w types.Value, _ types.Type) (types.Value, fault) {
			r, f := f(v.AsUint64(), w.AsUint64())
			return types.Uint64Value(r), f
		})
	}
	for op, f := range map[syntax.BinaryOp]func(x, y float64) float64{
		syntax.OpAdd: func(x, y float64) float64 { return x + y },
		syntax.OpSub: func(x, y float64) float64 { return x - y },
		syntax.OpMul: func(x, y float64) float64 { return x * y },
		syntax.OpDiv: func(x, y float64) float64 { return x / y },
	} {
		div := op == syntax.OpDiv
		add(op, types.Float64, types.Float64, firstType, func(v, w types.Value, _ types.Type) (types.Value, fault) {
			if div && w.AsFloat64() == 0 {
				return types.Value{}, byZero
			}
			// The operands are finite, so the result is NaN or infinite
			// only when it overflows.
			r := f(v.AsFloat64(), w.AsFloat64())
			if math.IsInf(r, 0) || math.IsNaN(r) {
				return types.Value{}, outside
			}
			return types.Float64Value(r), noFault
		})
	}
	add(syntax.OpAdd, types.Decimal, types.Decimal, decimalResult(func(s1, s2 int) int { return max(s1, s2) }), exactDecimal(decimal.Decimal.Add))
	add(syntax.OpSub, types.Decimal, types.Decimal, decimalResult(func(s1, s2 int) int { return max(s1, s2) }), exactDecimal(decimal.Decimal.Sub))
	add(syntax.OpMul, types.Decimal, types.Decimal, decimalResult(func(s1, s2 int) int { return min(s1+s2, decimal.MaxDigits) }), exactDecimal(decimal.Decimal.Mul))
	add(syntax.OpDiv, types.Decimal, types.Decimal, decimalResult(func(s1, s2 int) int { return max(s1, s2, 9) }), func(v, w types.Value, t types.Type) (types.Value, fault) {
		if w.AsDecimal().Sign() == 0 {
			return types.Value{}, byZero
		}
		q, ok := v.AsDecimal().Div(w.AsDecimal(), t.Scale())
		if !ok {
			return types.Value{}, outside
		}
		return types.DecimalValue(q), noFault
	})

	// The times. A TIMESTAMP that moves by an INTERVAL keeps the time zone
	// of its type.
	moveTimestamp := func(sign int64) func(v, w types.Value, _ types.Type) (types.Value, fault) {
		return func(v, w types.Value, _ types.Type) (types.Value, fault) {
			i := w.AsInterval()
			if sign < 0 {
				i = i.Neg()
			}
			ts, ok := v.AsTimestamp().Add(i)
			if !ok {
				return types.Value{}, outside
			}
			return types.TimestampValue(ts), noFault
		}
	}
	add(syntax.OpAdd, types.Timestamp, types.Interval, firstType, moveTimestamp(1))
	add(syntax.OpSub, types.Timestamp, types.Interval, firstType, moveTimestamp(-1))
	add(syntax.OpSub, types.Timestamp, types.Timestamp, kindType(types.Interval), func(v, w types.Value, _ types.Type) (types.Value, fault) {
		return types.IntervalValue(v.AsTimestamp().Sub(w.AsTimestamp())), noFault
	})
	moveDate := func(sign int64) func(v, w types.Value, _ types.Type) (types.Value, fault) {
		return func(v, w types.Value, _ types.Type) (types.Value, fault) {
			days, whole := w.AsInterval().Days()
			if !whole {
				return types.Value{}, partDay
			}
			d, ok := v.AsDate().AddDays(sign * days)
			if !ok {
				return types.Value{}, outside
			}
			return types.DateValue(d), noFault
		}
	}
	add(syntax.OpAdd, types.Date, types.Interval, firstType, moveDate(1))
	add(syntax.OpSub, types.Date, types.Interval, firstType, moveDate(-1))
	add(syntax.OpSub, types.Date, types.Date, kindType(types.Int64), func(v, w types.Value, _ types.Type) (types.Value, fault) {
		return types.Int64Value(v.AsDate().Sub(w.AsDate())), noFault
	})
	addInterval := func(sign int64) func(v, w types.Value, _ types.Type) (types.Value, fault) {
		return func(v, w types.Value, _ types.Type) (types.Value, fault) {
			j := w.AsInterval()
			if sign < 0 {
				j = j.Neg()
			}
			return intervalResult(v.AsInterval().Add(j))
		}
	}
	add(syntax.OpAdd, types.Interval, types.Interval, firstType, addInterval(1))
	add(syntax.OpSub, types.Interval, types.Interval, firstType, addInterval(-1))
	add(syntax.OpMul, types.Interval, types.Int64, firstType, func(v, w types.Value, _ types.Type) (types.Value, fault) {
		return intervalResult(v.AsInterval().Mul(w.AsInt64()))
	})
	add(syntax.OpDiv, types.Interval, types.Int64, firstType, func(v, w types.Value, _ types.Type) (types.Value, fault) {
		if w.AsInt64() == 0 {
			return types.Value{}, byZero
		}
		return types.IntervalValue(v.AsInterval().Div(w.AsInt64())), noFault
	})
	return forms
}()

// arithForms holds each form of arithTable by its operator and kinds.
var arithForms = func() map[arithKey]arithForm {
	m := make(map[arithKey]arithForm, len(arithTable))
	for _, f := range arithTable {
		m[f.arithKey] = f
	}
	return m
}()

// firstType is the result type of a form whose result has the type of its first
// operand.
func firstType(x, _ types.Type) types.Type { return x }

// kindType returns the result type of a form whose result has the type of the
// kind k.
func kindType(k types.Kind) func(x, y types.Type) types.Type {
	return func(types.Type, types.Type) types.Type { return types.Of(k) }
}

// decimalResult returns the result type of a form of DECIMAL: DECIMAL(38, s),
// with s from the scales of the operands.
func decimalResult(scale func(s1, s2 int) int) func(x, y types.Type) types.Type {
	return func(x, y types.Type) types.Type {
		// The scales are from 0 to 38, and so is s.
		t, _ := types.DecimalOf(decimal.MaxDigits, scale(x.Scale(), y.Scale()))
		return t
	}
}

// exactDecimal returns the computation of a form of DECIMAL whose result is
// exact: the result of op, which the type of the result holds.
func exactDecimal(op func(d, e decimal.Decimal) (decimal.Decimal, bool)) func(v, w types.Value, t types.Type) (types.Value, fault) {
	return func(v, w types.Value, t types.Type) (types.Value, fault) {
		r, ok := op(v.AsDecimal(), w.AsDecimal())
		if !ok || !r.FitsIn(t.Precision(), t.Scale()) {
			return types.Value{}, outside
		}
		return types.DecimalValue(r), noFault
	}
}

// intervalResult returns the INTERVAL i, or outside when ok is false.
func intervalResult(i timeval.Interval, ok bool) (types.Value, fault) {
	if !ok {
		return types.Value{}, outside
	}
	return types.IntervalValue(i), noFault
}

// The operations on INT64 and UINT64. Each returns outside for a result out
// of the range of its type, and byZero for a division or % by 0. Go's / and %
// round toward 0, and % has the sign of x.

func addInt64(x, y int64) (int64, fault) {
	r := x + y
	if (x^r)&(y^r) < 0 {
		return 0, outside
	}
	return r, noFault
}

func subInt64(x, y int64) (int64, fault) {
	r := x - y
	if (x^y)&(x^r) < 0 {
		return 0, outside
	}
	return r, noFault
}

func mulInt64(x, y int64) (int64, fault) {
	r := x * y
	if x != 0 && (r/x != y || x == -1 && y == math.MinInt64) {
		return 0, outside
	}
	return r, noFault
}

func divInt64(x, y int64) (int64, fault) {
	switch {
	case y == 0:
		return 0, byZero
	case x == math.MinInt64 && y == -1:
		return 0, outside
	}
	return x / y, noFault
}

func modInt64(x, y int64) (int64, fault) {
	if y == 0 {
		return 0, byZero
	}
	// math.MinInt64 % -1 is 0 in Go.
	return x % y, noFault
}

func addUint64(x, y uint64) (uint64, fault) {
	r, carry := bits.Add64(x, y, 0)
	if carry != 0 {
		return 0, outside
	}
	return r, noFault
}

func subUint64(x, y uint64) (uint64, fault) {
	r, borrow := bits.Sub64(x, y, 0)
	if borrow != 0 {
		return 0, outside
	}
	return r, noFault
}

func mulUint64(x, y uint64) (uint64, fault) {
	hi, lo := bits.Mul64(x, y)
	if hi != 0 {
		return 0, outside
	}
	return lo, noFault
}

func divUint64(x, y uint64) (uint64, fault) {
	if y == 0 {
		return 0, byZero
	}
	return x / y, noFault
}

func modUint64(x, y uint64) (uint64, fault) {
	if y == 0 {
		return 0, byZero
	}
	return x % y, noFault
}

// arithExpect returns what a literal operand of the operator op expects,
// where the other operand has the type known, before the literal when
// knownFirst is true. A numeric type expects itself: a DECIMAL expects a
// number with its own digits, as the result type of DECIMAL comes from the
// scales of both operands. An INTERVAL before * and / expects an INT64.
// Other types expect nothing, so that a literal keeps the type of its form.
func arithExpect(op syntax.BinaryOp, known types.Type, knownFirst bool) expect {
	t := known.NonNull()
	// The other kinds take no literal of another form.
	//exhaustive:ignore
	switch t.Kind() {
	case types.Int64, types.Uint64, types.Float64:
		return expect{t: t}
	case types.Decimal:
		return expect{t: t, compare: true}
	case types.Interval:
		if knownFirst && (op == syntax.OpMul || op == syntax.OpDiv) {
			return expect{t: types.Of(types.Int64)}
		}
	}
	return expect{}
}

// compileArith checks a chain of the arithmetic operators of one level,
// such as a + b - c.
func (b *binder) compileArith(e *syntax.Fold, sc *scope) (*Expr, error) {
	first, y0, err := b.arithFirst(e, sc)
	if err != nil {
		return nil, err
	}
	typ := first.typ
	steps := make([]foldStep, len(e.Steps))
	for i, s := range e.Steps {
		y := y0
		if i > 0 || y == nil {
			want := arithExpect(s.Op, typ, true)
			if i == 0 && rank(e.First) == takesAll {
				// Two literals keep the types of their forms, as the
				// operands of a comparison do.
				want = expect{}
			}
			if y, err = b.compileAs(s.Y, sc, want); err != nil {
				return nil, err
			}
		}
		if steps[i], typ, err = arithStep(s, typ, y); err != nil {
			return nil, err
		}
	}
	return folded(typ, first, steps), nil
}

// arithFirst checks the first operand of the chain e. When it is a literal
// and the operand of the first step is not, as in 2 * qty, it checks that
// operand first, returns it as y, and the literal expects its type.
func (b *binder) arithFirst(e *syntax.Fold, sc *scope) (first, y *Expr, err error) {
	s := e.Steps[0]
	if rank(e.First) != takesAll || rank(s.Y) == takesAll {
		first, err = b.compile(e.First, sc)
		return first, nil, err
	}
	if y, err = b.compile(s.Y, sc); err != nil {
		return nil, nil, err
	}
	first, err = b.compileAs(e.First, sc, arithExpect(s.Op, y.typ, false))
	return first, y, err
}

// arithStep checks the step s of a chain, whose operand is y, where the
// value so far has the type x. It returns the step and the type of its
// result.
func arithStep(s syntax.Step, x types.Type, y *Expr) (foldStep, types.Type, error) {
	name := arithNames[s.Op]
	if isNull(x) && isNull(y.typ) {
		return foldStep{y: y, apply: func(types.Value, types.Value) (types.Value, error) { return types.Null(), nil }}, types.Type{}, nil
	}
	nullable := isNull(x) || isNull(y.typ) || x.Nullable() || y.typ.Nullable()
	xt, yt, err := operandTypes(s, name, x, y.typ)
	if err != nil {
		return foldStep{}, types.Type{}, err
	}
	form, ok := arithForms[arithKey{s.Op, xt.Kind(), yt.Kind()}]
	if !ok {
		if _, other := arithForms[arithKey{s.Op, yt.Kind(), xt.Kind()}]; other {
			return foldStep{}, types.Type{}, mismatch(s.At, fmt.Sprintf("the operator %s does not take the types %s and %s in this order; write the operand of the type %s first", name, x, y.typ, y.typ))
		}
		return foldStep{}, types.Type{}, mismatch(s.At, fmt.Sprintf("the operator %s does not take operands of the types %s and %s", name, x, y.typ))
	}
	t := form.result(xt.NonNull(), yt.NonNull())
	where := site{what: "the operator " + name, at: s.At, typ: t}
	if nullable {
		// The result types of the forms can be Nullable.
		t, _ = types.NullableOf(t)
	}
	return foldStep{y: y, apply: func(v, w types.Value) (types.Value, error) {
		if v.IsNull() || w.IsNull() {
			return types.Null(), nil
		}
		r, f := form.apply(v, w, where.typ)
		if f != noFault {
			return types.Value{}, where.err(f)
		}
		return r, nil
	}}, t, nil
}

// operandTypes returns the types x and y of the operands of the step s,
// whose operator has the name name, with a type for NULL alone: the type of
// the other operand, where the operator takes two operands of that type,
// and otherwise the type that the form of the other operand takes. One of
// x and y is not NULL alone.
func operandTypes(s syntax.Step, name string, x, y types.Type) (types.Type, types.Type, error) {
	known, knownFirst := x, true
	switch {
	case isNull(x):
		known, knownFirst = y, false
	case !isNull(y):
		return x, y, nil
	}
	k := known.Kind()
	t, ok := known.NonNull(), false
	if _, ok = arithForms[arithKey{s.Op, k, k}]; !ok {
		for _, f := range arithTable {
			switch {
			case f.op != s.Op:
			case knownFirst && f.x == k:
				t, ok = types.Of(f.y), true
			case !knownFirst && f.y == k:
				t, ok = types.Of(f.x), true
			}
			if ok {
				break
			}
		}
	}
	switch {
	case !ok && knownFirst:
		return types.Type{}, types.Type{}, mismatch(s.At, fmt.Sprintf("the operator %s does not take a %s as its first operand", name, x))
	case !ok:
		return types.Type{}, types.Type{}, mismatch(s.At, fmt.Sprintf("the operator %s does not take a %s as its second operand", name, y))
	case knownFirst:
		return x, t, nil
	}
	return t, y, nil
}

// negations holds the unary '-' of each kind that it takes. The type of the
// result is the type of the operand.
var negations = map[types.Kind]func(v types.Value) (types.Value, fault){
	types.Int64: func(v types.Value) (types.Value, fault) {
		if v.AsInt64() == math.MinInt64 {
			return types.Value{}, outside
		}
		return types.Int64Value(-v.AsInt64()), noFault
	},
	types.Decimal: func(v types.Value) (types.Value, fault) { return types.DecimalValue(v.AsDecimal().Neg()), noFault },
	types.Float64: func(v types.Value) (types.Value, fault) { return types.Float64Value(-v.AsFloat64()), noFault },
}

// compileNeg checks the unary '-' of an expression other than a numeric
// literal. It takes INT64, DECIMAL, and FLOAT64, and its result has the type
// of its operand.
func (b *binder) compileNeg(e *syntax.Unary, sc *scope) (*Expr, error) {
	x, err := b.compile(e.X, sc)
	if err != nil {
		return nil, err
	}
	return unaryNumeric(x, site{what: "the operator -", at: e.At, typ: x.typ.NonNull()}, negations, func() error {
		return mismatch(e.At, fmt.Sprintf("the operator - takes INT64, DECIMAL, or FLOAT64, and its operand has the type %s", x.typ))
	})
}

// unaryNumeric returns the expression of an operation on x, at the site s,
// that ops computes for each kind that it takes. The result has the type of
// x, and is NULL for NULL. It fails with the error of refuse for another
// kind.
func unaryNumeric(x *Expr, s site, ops map[types.Kind]func(types.Value) (types.Value, fault), refuse func() error) (*Expr, error) {
	op, ok := ops[x.typ.Kind()]
	if !ok && !isNull(x.typ) {
		return nil, refuse()
	}
	return newExpr(x.typ, func(row []types.Value, env *Env) (types.Value, error) {
		v, err := x.eval(row, env)
		if err != nil || v.IsNull() {
			return v, err
		}
		r, f := op(v)
		if f != noFault {
			return types.Value{}, s.err(f)
		}
		return r, nil
	}, x), nil
}

// arguments checks that the call e of the function name has n arguments. A
// call with another number of arguments is not a form of the function, so it
// fails with SQL_SYNTAX at the call.
func arguments(e *syntax.Call, name string, n int) error {
	if len(e.Args) == n {
		return nil
	}
	count := "1 argument"
	if n != 1 {
		count = strconv.Itoa(n) + " arguments"
	}
	//msgcheck:allow name is the name of a function of the DB, and the counts are numbers
	return at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the function %s takes %s, and the call has %d", name, count, len(e.Args))), e.Pos())
}

// absolutes holds abs of each kind that it takes. The type of the result is
// the type of the argument.
var absolutes = map[types.Kind]func(v types.Value) (types.Value, fault){
	types.Int64: func(v types.Value) (types.Value, fault) {
		x := v.AsInt64()
		if x == math.MinInt64 {
			return types.Value{}, outside
		}
		return types.Int64Value(max(x, -x)), noFault
	},
	types.Uint64:  func(v types.Value) (types.Value, fault) { return v, noFault },
	types.Decimal: func(v types.Value) (types.Value, fault) { return types.DecimalValue(v.AsDecimal().Abs()), noFault },
	types.Float64: func(v types.Value) (types.Value, fault) { return types.Float64Value(math.Abs(v.AsFloat64())), noFault },
}

// compileAbs checks abs(x): the absolute value of an INT64, a UINT64, a
// DECIMAL, or a FLOAT64, of the type of x.
func compileAbs(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	if err := arguments(e, "abs", 1); err != nil {
		return nil, err
	}
	x, err := b.compile(e.Args[0], sc)
	if err != nil {
		return nil, err
	}
	return unaryNumeric(x, site{what: "the function abs", at: e.Pos(), typ: x.typ.NonNull()}, absolutes, func() error {
		return mismatch(e.Args[0].Pos(), fmt.Sprintf("the function abs takes INT64, UINT64, DECIMAL, or FLOAT64, and its argument has the type %s", x.typ))
	})
}

// compileRound returns the check of the call of round(x, s) or
// round_half_even(x, s), whose name is name, and which rounds with round:
// x rounded to s digits after the point, of the type DECIMAL(38, s). x is a
// DECIMAL, and a numeric literal there keeps its own digits. s is an
// integer literal from 0 to 38, as the type of the result depends on it.
func compileRound(name string, round func(d decimal.Decimal, s int) decimal.Decimal) func(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	anyDecimal, _ := types.DecimalOf(decimal.MaxDigits, 0)
	return func(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
		if err := arguments(e, name, 2); err != nil {
			return nil, err
		}
		x, err := b.compileAs(e.Args[0], sc, expect{t: anyDecimal, compare: true})
		if err != nil {
			return nil, err
		}
		if !isNull(x.typ) && x.typ.Kind() != types.Decimal {
			return nil, mismatch(e.Args[0].Pos(), fmt.Sprintf("the function %s takes a DECIMAL, and its argument has the type %s", name, x.typ))
		}
		s, err := scaleLiteral(name, e.Args[1])
		if err != nil {
			return nil, err
		}
		// s is from 0 to 38.
		t, _ := types.DecimalOf(decimal.MaxDigits, s)
		where := site{what: "the function " + name, at: e.Pos(), typ: t}
		if x.typ.Nullable() || isNull(x.typ) {
			t, _ = types.NullableOf(t)
		}
		return newExpr(t, func(row []types.Value, env *Env) (types.Value, error) {
			v, err := x.eval(row, env)
			if err != nil || v.IsNull() {
				return v, err
			}
			r := round(v.AsDecimal(), s)
			if !r.FitsIn(decimal.MaxDigits, s) {
				return types.Value{}, where.err(outside)
			}
			return types.DecimalValue(r), nil
		}, x), nil
	}
}

// scaleLiteral returns the scale that the argument e of the function name
// gives: an integer literal, with an optional sign -, from 0 to 38. It
// fails with TYPE_MISMATCH for another expression, and with
// VALUE_OUT_OF_RANGE for a number out of the range.
func scaleLiteral(name string, e syntax.Expr) (int, error) {
	l, _ := e.(*syntax.Literal)
	negative := false
	if u, ok := e.(*syntax.Unary); ok {
		l, negative = negativeNumber(u)
	}
	if l == nil || l.Kind != syntax.LiteralInt {
		return 0, mismatch(e.Pos(), fmt.Sprintf("the function %s takes an integer literal as its scale, the number of digits after the point of its result", name))
	}
	s, err := strconv.Atoi(l.Text)
	if err != nil || negative && s != 0 || s > decimal.MaxDigits {
		//msgcheck:allow name is the name of a function of the DB, and the offset and the limit are numbers
		return 0, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the scale of the function %s at the offset %d is out of the range 0 to %d", name, e.Pos(), decimal.MaxDigits))
	}
	return s, nil
}
