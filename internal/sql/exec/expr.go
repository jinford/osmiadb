package exec

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/types"
)

// literalKinds holds the kind of the value of each kind of literal that the
// executor builds. NULL has no kind.
var literalKinds = map[syntax.LiteralKind]types.Kind{
	syntax.LiteralInt:    types.Int64,
	syntax.LiteralString: types.String,
	syntax.LiteralBool:   types.Bool,
}

// value returns the value of the expression e, which a statement writes to
// a column of the type want. The executor builds a literal and a parameter
// as an expression. A value of another kind than the kind of want is
// TYPE_MISMATCH. The caller checks NULL against the column.
func (r *run) value(e syntax.Expr, want types.Type) (types.Value, error) {
	switch e := e.(type) {
	case *syntax.Param:
		v := r.params[e.Index]
		if !v.IsNull() && v.Kind() != want.Kind {
			return types.Value{}, mismatch(e.At, fmt.Sprintf("the parameter %d has the type %s, and the column has the type %s", e.Index+1, v.Kind(), want))
		}
		return v, nil
	case *syntax.Literal:
		return literal(e, want)
	}
	return types.Value{}, notBuilt("this server builds only literals and parameters as the values of a statement")
}

// literal returns the value of the literal l, which a statement writes to a
// column of the type want.
func literal(l *syntax.Literal, want types.Type) (types.Value, error) {
	if l.Kind == syntax.LiteralNull {
		return types.Null(), nil
	}
	kind, ok := literalKinds[l.Kind]
	if !ok {
		return types.Value{}, notBuilt("this server builds only the literals of INT64, STRING, BOOL, and NULL")
	}
	if kind != want.Kind {
		if kind == types.String {
			return types.Value{}, notBuilt("this server does not read a string literal as a literal of another type")
		}
		return types.Value{}, mismatch(l.At, fmt.Sprintf("the literal has the type %s, and the column has the type %s", kind, want))
	}
	switch kind {
	case types.Int64:
		v, err := strconv.ParseInt(l.Text, 10, 64)
		if errors.Is(err, strconv.ErrRange) {
			return types.Value{}, dberr.New(reasons.ValueOutOfRange, "the integer literal is out of the range of INT64")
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

// mismatch returns the TYPE_MISMATCH error at the offset at of the
// statement.
func mismatch(at int, msg string) error {
	//msgcheck:allow the callers build the message from positions and the names of types; the offset is a number
	return dberr.New(reasons.TypeMismatch, msg, dberr.Field(reasons.MetadataSqlOffset, strconv.Itoa(at)))
}
