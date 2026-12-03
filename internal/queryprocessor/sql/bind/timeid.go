package bind

import (
	"fmt"
	"time"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/functions"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/timeval"
)

// The functions of the time and of the IDs.

// Now is the kernel of now(). Its value is the transaction time of the Env,
// a TIMESTAMP in UTC. Every call in a run of a statement has the same value,
// and so has every statement of the transaction.
func (scalars) Now(functions.Signature) scalarKernel {
	return func(c *call) (*Expr, error) {
		return c.expr(func(_ argValues, env *Env) (types.Value, error) {
			ts, err := timeval.TimestampFromUnix(env.Now.Unix(), int32(env.Now.Nanosecond()))
			if err != nil {
				//msgcheck:allow the transaction time is the leader time, not a value of the data
				return types.Value{}, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("NOW() has no value: the transaction time %s is outside the range of TIMESTAMP, 0001-01-01T00:00:00Z to 9999-12-31T23:59:59.999999Z", env.Now.UTC().Format(time.RFC3339Nano)))
			}
			return types.TimestampValue(ts), nil
		})
	}
}

// DateTrunc, TimeBucket, and DatePart are the kernels of date_trunc,
// time_bucket, and date_part, which this server does not run.
func (scalars) DateTrunc(functions.Signature) scalarKernel  { return unbuiltScalar }
func (scalars) TimeBucket(functions.Signature) scalarKernel { return unbuiltScalar }
func (scalars) DatePart(functions.Signature) scalarKernel   { return unbuiltScalar }

func (scalars) Uuidv7(functions.Signature) scalarKernel {
	return newUUID(func(ids IDs) types.Value { return types.UUIDValue(ids.NewV7()) })
}

func (scalars) Uuidv4(functions.Signature) scalarKernel {
	return newUUID(func(ids IDs) types.Value { return types.UUIDValue(ids.NewV4()) })
}

// newUUID returns the kernel of a function that gives a new UUID at each
// evaluation: the value that gen takes from the IDs of the Env. The function
// is volatile, so the statement evaluates the call at each place where the
// order of the evaluation reaches it.
func newUUID(gen func(IDs) types.Value) scalarKernel {
	return func(c *call) (*Expr, error) {
		return c.expr(func(_ argValues, env *Env) (types.Value, error) { return gen(env.IDs), nil })
	}
}
