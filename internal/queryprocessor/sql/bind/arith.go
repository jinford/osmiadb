package bind

import (
	"fmt"
	"math"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The arithmetic: the unary '-', the operators +, -, *, /, and %, and the
// numeric functions. The server runs '-', +, and - on INT64.

func init() {
	register(
		function{name: "abs"},
		function{name: "round"},
		function{name: "round_half_even"},
	)
}

// compileNeg checks the unary '-' of an expression other than a numeric
// literal. Its operand is an INT64.
func (b *binder) compileNeg(e *syntax.Unary, sc *scope) (*Expr, error) {
	x, err := b.compile(e.X, sc)
	if err != nil {
		return nil, err
	}
	if !isNull(x.typ) && x.typ.Kind() != types.Int64 {
		return nil, mismatch(e.At, fmt.Sprintf("the operator - takes %s, and its operand has the type %s", types.Int64, x.typ))
	}
	return newExpr(scalar(types.Int64, x.typ.Nullable() || isNull(x.typ)), func(row []types.Value, env *Env) (types.Value, error) {
		v, err := x.eval(row, env)
		if err != nil || v.IsNull() {
			return v, err
		}
		if v.AsInt64() == math.MinInt64 {
			return types.Value{}, outOfRange(e.At, "-")
		}
		return types.Int64Value(-v.AsInt64()), nil
	}, x), nil
}

// arithExpect returns what the right operand of the arithmetic operator op
// expects, where the value so far has the type left. It expects no type, so
// a literal operand keeps the type of its form.
func arithExpect(op syntax.BinaryOp, left types.Type) expect { return expect{} }

// compileArith checks a chain of the arithmetic operators of one level,
// such as a + b - c.
func (b *binder) compileArith(e *syntax.Fold, sc *scope) (*Expr, error) {
	// The last step is the outermost operator of the chain, so its error
	// comes first.
	for i := len(e.Steps) - 1; i >= 0; i-- {
		if op := e.Steps[i].Op; op != syntax.OpAdd && op != syntax.OpSub {
			return nil, notBuilt(notBuiltBinary)
		}
	}
	first, err := b.compile(e.First, sc)
	if err != nil {
		return nil, err
	}
	typ := first.typ
	steps := make([]foldStep, len(e.Steps))
	for i, s := range e.Steps {
		y, err := b.compileAs(s.Y, sc, arithExpect(s.Op, typ))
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
		sub, at := s.Op == syntax.OpSub, s.At
		steps[i] = foldStep{y: y, apply: func(v, w types.Value) (types.Value, error) {
			if v.IsNull() || w.IsNull() {
				return types.Null(), nil
			}
			return addInt64(v.AsInt64(), w.AsInt64(), sub, at)
		}}
	}
	return folded(typ, first, steps), nil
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

// outOfRange returns the VALUE_OUT_OF_RANGE error of the operator op at the
// offset at, whose result is out of the range of INT64.
func outOfRange(at int, op string) error {
	//msgcheck:allow op is the name of an operator, a constant of the callers
	return dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the result of the operator %s at the offset %d is out of the range of INT64", op, at))
}
