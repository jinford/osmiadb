package bind

import (
	"github.com/osmiadb/osmia/internal/gen/defs/functions"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// aggregateKernel is the kernel of a signature of an aggregate function. It
// takes the call c after its check, and returns the function that makes the
// state of the aggregate over one group of rows.
type aggregateKernel func(c *call) (func() accumulator, error)

// accumulator is the state of an aggregate function over one group of rows.
// The caller of add gives it the values that the function reads: the values
// of the argument that are not NULL, as each aggregate function with an
// argument ignores NULL, and once only each value for DISTINCT. A call with
// * has no argument, and add takes NULL for each row. A group without a
// value has the result that the form gives for no rows, functions.Form.Empty,
// and calls no method.
type accumulator interface {
	// add takes the value v of one row of the group.
	add(v types.Value, env *Env) error
	// result returns the value of the function over the values that add
	// took, of the type of the call.
	result() (types.Value, error)
}

// aggregates holds the kernels of the signatures of the aggregate functions.
type aggregates struct{}

// aggregateKernels holds the kernel of each signature of the aggregate
// functions.
var aggregateKernels = functions.AggregateKernels[aggregateKernel](aggregates{})

// compileAggregate checks the call e of an aggregate function, whose form is
// form, in the scope sc.
func (b *binder) compileAggregate(form functions.Form, e *syntax.Call, sc *scope) (*Expr, error) {
	c, err := b.bindCall(form, e, sc)
	if err != nil {
		return nil, err
	}
	if _, err := aggregateKernels.Of(c.sig)(c); err != nil {
		return nil, err
	}
	// No query keeps the state of a group, so a call that its kernel takes
	// fails too.
	return nil, notBuilt("this server does not run the function " + c.name)
}

// notRun is the kernel of an aggregate function that this server does not
// run: a call of it fails with UNIMPLEMENTED.
func notRun(c *call) (func() accumulator, error) {
	return nil, notBuilt("this server does not run the function " + c.name)
}

func (aggregates) CountStar(functions.Signature) aggregateKernel  { return notRun }
func (aggregates) CountAny(functions.Signature) aggregateKernel   { return notRun }
func (aggregates) SumInt64(functions.Signature) aggregateKernel   { return notRun }
func (aggregates) SumUint64(functions.Signature) aggregateKernel  { return notRun }
func (aggregates) SumDecimal(functions.Signature) aggregateKernel { return notRun }
func (aggregates) SumFloat64(functions.Signature) aggregateKernel { return notRun }
func (aggregates) AvgInt64(functions.Signature) aggregateKernel   { return notRun }
func (aggregates) AvgUint64(functions.Signature) aggregateKernel  { return notRun }
func (aggregates) AvgDecimal(functions.Signature) aggregateKernel { return notRun }
func (aggregates) AvgFloat64(functions.Signature) aggregateKernel { return notRun }
func (aggregates) Min(functions.Signature) aggregateKernel        { return notRun }
func (aggregates) Max(functions.Signature) aggregateKernel        { return notRun }
