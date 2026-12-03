package bind

import (
	"fmt"
	"math"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/functions"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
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

// Aggregate is a call of an aggregate function in a grouped query.
type Aggregate struct {
	// Arg is the argument of the call, which reads the row of FROM, or nil
	// for count(*).
	Arg *Expr
	// Distinct is true when the call takes each value of its argument once,
	// as count(DISTINCT x) does.
	Distinct bool
	// start makes the state of the call over one group.
	start func() accumulator
	// empty is the value of the call over a group in which it took no
	// value.
	empty types.Value
	// keeps is true when the state of the call keeps a value of its
	// argument, as min and max do.
	keeps bool
}

// Keeps reports whether the state of a keeps a value of its argument, as
// min and max do: State.Kept returns it.
func (a *Aggregate) Keeps() bool { return a.keeps }

// valueKeeper is an accumulator that keeps a value of its argument.
type valueKeeper interface {
	// kept returns the value, or NULL before add took one.
	kept() types.Value
}

// State is the state of an aggregate over the rows of one group.
type State struct {
	acc   accumulator
	empty types.Value
	took  bool
}

// Start returns the state of a over a group with no row.
func (a *Aggregate) Start() State { return State{acc: a.start(), empty: a.empty} }

// Add takes the value v of the argument of the call for a row of the
// group. The caller gives it each value that is not NULL, once only each
// value for DISTINCT, and NULL for each row for count(*).
func (s *State) Add(v types.Value, env *Env) error {
	s.took = true
	return s.acc.add(v, env)
}

// Kept returns the value of the argument that the state keeps, when its
// call Keeps, and NULL otherwise.
func (s *State) Kept() types.Value {
	if k, ok := s.acc.(valueKeeper); ok {
		return k.kept()
	}
	return types.Null()
}

// Result returns the value of the call over the values that Add took, or
// the value of the function for no rows when Add took none.
func (s *State) Result() (types.Value, error) {
	if !s.took {
		return s.empty, nil
	}
	return s.acc.result()
}

// compileAggregate checks the call e of an aggregate function, whose form is
// form, in the scope sc. Its argument reads the row of FROM of the grouped
// query of sc, and the query takes the call as one of its aggregates. The
// expression of the call reads the value of the aggregate from the row of a
// group. The result is Nullable when the function returns NULL for no
// rows: a group can have no value that is not NULL.
//
// A call in a scope of no grouped query fails with INVALID_REQUEST: in
// WHERE, in ON, in GROUP BY, in the argument of another aggregate, and in a
// statement that is no query. So does a call whose argument reads the rows of
// the queries that enclose its query, and no row of its query.
func (b *binder) compileAggregate(form functions.Form, e *syntax.Call, sc *scope) (*Expr, error) {
	name := form.Function().Name()
	g := sc.group
	if g == nil {
		//msgcheck:allow the name is the name of a function of the DB, and the offset is a number
		return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the aggregate function %s at the offset %d is in a place that takes none; an aggregate function is in the items of a SELECT, in HAVING, or in ORDER BY, and not in the argument of another", name, e.Pos()))
	}
	c, err := b.bindCall(form, e, g.rows)
	if err != nil {
		return nil, err
	}
	start, err := aggregateKernels.Of(c.sig)(c)
	if err != nil {
		return nil, err
	}
	a := &Aggregate{Distinct: e.Distinct, start: start}
	_, a.keeps = start().(valueKeeper)
	if len(c.args) > 0 {
		a.Arg = c.args[0]
		if d := a.Arg.Deps; d.Items == 0 && d.Outer {
			//msgcheck:allow the name is the name of a function of the DB, and the offset is a number
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the argument of the aggregate function %s at the offset %d reads columns of a query that encloses its query, and no column of its query; the call aggregates the rows of its query, so write it in the query of the columns", name, e.Pos()))
		}
	}
	typ := c.typ
	switch form.Empty() {
	case functions.EmptyResultZero:
		// count is the function with this result, and it returns INT64.
		a.empty = types.Int64Value(0)
	case functions.EmptyResultNull:
		if !isNull(typ) && !typ.Nullable() {
			// The types of the results of sum and avg can be Nullable.
			typ, _ = types.NullableOf(typ)
		}
		a.empty = types.Null()
	}
	slot := len(g.query.Keys) + len(g.query.Aggregates)
	g.query.Aggregates = append(g.query.Aggregates, a)
	return column(slot, 0, "", typ, 0), nil
}

// The kernels of the aggregate functions.

func (aggregates) CountStar(functions.Signature) aggregateKernel { return counting }
func (aggregates) CountAny(functions.Signature) aggregateKernel  { return counting }

func (aggregates) SumInt64(functions.Signature) aggregateKernel {
	return exactKernel(func(_ *call, s *exactSum) (types.Value, bool) {
		d, ok := s.sum.Total()
		hi, lo, fits := d.Unscaled(0)
		return types.Int64Value(int64(lo)), ok && fits && hi == int64(lo)>>63
	})
}

func (aggregates) SumUint64(functions.Signature) aggregateKernel {
	return exactKernel(func(_ *call, s *exactSum) (types.Value, bool) {
		d, ok := s.sum.Total()
		hi, lo, fits := d.Unscaled(0)
		return types.Uint64Value(lo), ok && fits && hi == 0
	})
}

func (aggregates) SumDecimal(functions.Signature) aggregateKernel {
	return exactKernel(func(c *call, s *exactSum) (types.Value, bool) {
		d, ok := s.sum.Total()
		return types.DecimalValue(d), ok && d.FitsIn(c.typ.Precision(), c.typ.Scale())
	})
}

func (aggregates) SumFloat64(functions.Signature) aggregateKernel { return floatKernel(false) }

func (aggregates) AvgInt64(functions.Signature) aggregateKernel   { return exactKernel(mean) }
func (aggregates) AvgUint64(functions.Signature) aggregateKernel  { return exactKernel(mean) }
func (aggregates) AvgDecimal(functions.Signature) aggregateKernel { return exactKernel(mean) }
func (aggregates) AvgFloat64(functions.Signature) aggregateKernel { return floatKernel(true) }

// The kernels of percentile, which this server does not run.
func (aggregates) PercentileInt64Float64Literal(functions.Signature) aggregateKernel {
	return unbuiltAggregate
}
func (aggregates) PercentileUint64Float64Literal(functions.Signature) aggregateKernel {
	return unbuiltAggregate
}
func (aggregates) PercentileDecimalFloat64Literal(functions.Signature) aggregateKernel {
	return unbuiltAggregate
}
func (aggregates) PercentileFloat64Float64Literal(functions.Signature) aggregateKernel {
	return unbuiltAggregate
}

// unbuiltAggregate is the kernel of an aggregate function that this server
// does not run: the call fails with UNIMPLEMENTED.
func unbuiltAggregate(c *call) (func() accumulator, error) {
	return nil, notBuilt("this server does not run the function " + c.name)
}

func (aggregates) Min(functions.Signature) aggregateKernel { return extremeKernel(-1) }
func (aggregates) Max(functions.Signature) aggregateKernel { return extremeKernel(1) }

// counting is the kernel of count: it counts the values that it takes.
func counting(*call) (func() accumulator, error) {
	return func() accumulator { return new(counter) }, nil
}

type counter struct{ n int64 }

func (s *counter) add(types.Value, *Env) error  { s.n++; return nil }
func (s *counter) result() (types.Value, error) { return types.Int64Value(s.n), nil }

// exactKernel returns the kernel of sum or avg of INT64, UINT64, or DECIMAL.
// Its state is the exact sum of the values and their number, so the result
// does not depend on the order of the rows, and a sum fails only when its
// result is out of the range of its type. out returns the result of the call
// c, and whether its type holds it.
func exactKernel(out func(c *call, s *exactSum) (types.Value, bool)) aggregateKernel {
	return func(c *call) (func() accumulator, error) {
		return func() accumulator { return &exactSum{call: c, out: out} }, nil
	}
}

type exactSum struct {
	sum  decimal.Sum
	n    uint64
	call *call
	out  func(c *call, s *exactSum) (types.Value, bool)
}

func (s *exactSum) add(v types.Value, _ *Env) error {
	var d decimal.Decimal
	// The other kinds are not arguments of sum and avg.
	//exhaustive:ignore
	switch v.Kind() {
	case types.Int64:
		// An INT64 has fewer than 38 digits, which a Decimal holds.
		x := v.AsInt64()
		d, _ = decimal.FromUnscaled(x>>63, uint64(x), 0)
	case types.Uint64:
		d, _ = decimal.FromUnscaled(0, v.AsUint64(), 0)
	default:
		d = v.AsDecimal()
	}
	s.sum.Add(d)
	s.n++
	return nil
}

func (s *exactSum) result() (types.Value, error) {
	v, ok := s.out(s.call, s)
	if !ok {
		return types.Value{}, site{what: "the function " + s.call.name, at: s.call.at, typ: s.call.typ}.err(outside)
	}
	return v, nil
}

// mean is the result of avg of INT64, UINT64, and DECIMAL: the mean at the
// scale of the type of the call, rounded half away from 0.
func mean(c *call, s *exactSum) (types.Value, bool) {
	d, ok := s.sum.Mean(s.n, c.typ.Scale())
	return types.DecimalValue(d), ok
}

// floatKernel returns the kernel of sum of FLOAT64, or of avg when avg is
// true. Its state is the sum of the values in FLOAT64, which depends on the
// order of the values by the rounding of each step. A sum that is out of
// the range of FLOAT64 fails, for avg too.
func floatKernel(avg bool) aggregateKernel {
	return func(c *call) (func() accumulator, error) {
		where := site{what: "the function " + c.name, at: c.at, typ: c.typ}
		return func() accumulator { return &floatSum{avg: avg, where: where} }, nil
	}
}

type floatSum struct {
	sum   float64
	n     float64
	avg   bool
	where site
}

func (s *floatSum) add(v types.Value, _ *Env) error {
	s.sum += v.AsFloat64()
	s.n++
	// The values are finite, so the sum is infinite only when it overflows.
	if math.IsInf(s.sum, 0) {
		return s.where.err(outside)
	}
	return nil
}

func (s *floatSum) result() (types.Value, error) {
	if s.avg {
		return types.Float64Value(s.sum / s.n), nil
	}
	return types.Float64Value(s.sum), nil
}

// extremeKernel returns the kernel of min when want is -1, and of max when
// want is +1: its state is the first value of the values that it took for
// which types.Compare finds no value before it in the order of want.
func extremeKernel(want int) aggregateKernel {
	return func(*call) (func() accumulator, error) {
		return func() accumulator { return &extreme{want: want} }, nil
	}
}

type extreme struct {
	v    types.Value
	want int
}

func (s *extreme) add(v types.Value, env *Env) error {
	if !s.v.IsNull() {
		if err := env.step(v.Len() + s.v.Len()); err != nil {
			return err
		}
		if types.Compare(v, s.v) != s.want {
			return nil
		}
	}
	s.v = v
	return nil
}

func (s *extreme) result() (types.Value, error) { return s.v, nil }

func (s *extreme) kept() types.Value { return s.v }
