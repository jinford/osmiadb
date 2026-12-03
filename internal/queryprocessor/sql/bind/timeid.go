package bind

import (
	"fmt"
	"time"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/timeval"
)

// The functions of the time and of the IDs.

func init() {
	register(
		function{name: "now", compile: compileNow},
		function{name: "uuidv4", compile: compileUUID(func(ids IDs) types.Value { return types.UUIDValue(ids.NewV4()) }), volatile: true},
		function{name: "uuidv7", compile: compileUUID(func(ids IDs) types.Value { return types.UUIDValue(ids.NewV7()) }), volatile: true},
	)
}

// noArgs checks that the call e of the function name has no argument. An
// argument fails with SQL_SYNTAX at its offset, as a call that the grammar
// of the function does not have.
func noArgs(e *syntax.Call, name string) error {
	if len(e.Args) == 0 {
		return nil
	}
	//msgcheck:allow the name is the name of a function of the DB, a constant of the table
	return at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the function %s takes no argument, and the call has %d", name, len(e.Args))), e.Args[0].Pos())
}

// compileNow checks a call of NOW(). Its value is the transaction time of
// the Env, a TIMESTAMP in UTC. Every call in a run of a statement has the
// same value, and so has every statement of the transaction.
func compileNow(_ *binder, e *syntax.Call, _ *scope) (*Expr, error) {
	if err := noArgs(e, "now"); err != nil {
		return nil, err
	}
	return newExpr(types.Of(types.Timestamp), func(_ []types.Value, env *Env) (types.Value, error) {
		ts, err := timeval.TimestampFromUnix(env.Now.Unix(), int32(env.Now.Nanosecond()))
		if err != nil {
			//msgcheck:allow the transaction time is the leader time, not a value of the data
			return types.Value{}, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("NOW() has no value: the transaction time %s is outside the range of TIMESTAMP, 0001-01-01T00:00:00Z to 9999-12-31T23:59:59.999999Z", env.Now.UTC().Format(time.RFC3339Nano)))
		}
		return types.TimestampValue(ts), nil
	}), nil
}

// compileUUID returns the check of a call of a function that gives a new
// UUID at each evaluation: the value that gen takes from the IDs of the
// Env. The function is volatile, so the statement evaluates the call at
// each place where the order of the evaluation reaches it.
func compileUUID(gen func(IDs) types.Value) func(*binder, *syntax.Call, *scope) (*Expr, error) {
	return func(_ *binder, e *syntax.Call, _ *scope) (*Expr, error) {
		if err := noArgs(e, lowerASCII(e.Name.Name)); err != nil {
			return nil, err
		}
		return newExpr(types.Of(types.UUID), func(_ []types.Value, env *Env) (types.Value, error) {
			return gen(env.IDs), nil
		}), nil
	}
}
