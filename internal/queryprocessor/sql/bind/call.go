package bind

import (
	"fmt"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/functions"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/gen/defs/sqltypes"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/decimal"
)

// The functions of SQL are the functions of the list of the functions. A
// call finds its function by the name, without case, and compileCall checks
// the call of every function in the same way:
//
//   - The form of the call: * or arguments, DISTINCT, and the number of the
//     arguments, as the parameters of the forms of the function give them.
//   - The signature of the call: the first signature of the form whose
//     types its arguments have. The type of a parameter is a type, or a
//     rule that argTypeOf implements. NULL alone has every type.
//   - The type of the result, which the signature gives as a type, or as a
//     rule that resultType implements.
//
// Then the kernel of the signature builds the call: the expression of a
// scalar function, the state of an aggregate function over a group of rows,
// or the rows of a table function in FROM. Each signature has its kernel, so
// a signature without one does not compile.
//
// COALESCE and NULLIF are conditional expressions that SQL writes as calls,
// and not functions of the list: conditional gives their checks.

// testCalls holds the functions that the tests of the package add, by their
// names in lower case. compileCall finds a name there before it looks in the
// list of the functions.
var testCalls = map[string]func(b *binder, e *syntax.Call, sc *scope) (*Expr, error){}

// lowerASCII returns s with the ASCII letters in lower case. The names of
// the functions are ASCII, and a name does not depend on case, as a keyword.
func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// compileCall checks the call e of a function in the scope sc. A name that
// no function has fails with SQL_SYNTAX, as a name that the grammar does not
// have. A table function gives rows, which FROM reads: this server does not
// run a call of it in an expression, which fails with UNIMPLEMENTED. The
// call of a volatile function is Volatile.
func (b *binder) compileCall(e *syntax.Call, sc *scope) (*Expr, error) {
	name := lowerASCII(e.Name.Name)
	if compile, ok := testCalls[name]; ok {
		return compile(b, e, sc)
	}
	f, ok := functions.Lookup(name)
	if !ok {
		compile := conditional(name)
		switch {
		case compile == nil:
			//msgcheck:allow the name of a function is a name in the text of the statement, which the rule allows
			return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the DB has no function %s", name)), e.Pos())
		case e.Star || e.Distinct:
			return nil, shapeError(name, false, e)
		}
		return compile(b, e, sc)
	}
	if f.Kind() == functions.KindTable {
		return nil, notBuilt("this server runs the table function " + name + " only as an item of FROM")
	}
	form, err := callForm(f, e)
	if err != nil {
		return nil, err
	}
	var x *Expr
	if f.Kind() == functions.KindAggregate {
		x, err = b.compileAggregate(form, e, sc)
	} else {
		x, err = b.compileScalar(form, e, sc)
	}
	if err != nil {
		return nil, err
	}
	if f.Volatile() {
		x.Volatile = true
		b.volatile++
	}
	return x, nil
}

// scalarKernel is the kernel of a signature of a scalar function: it returns
// the expression of the call c, whose arguments have the types of the
// signature.
type scalarKernel func(c *call) (*Expr, error)

// scalars holds the kernels of the signatures of the scalar functions. The
// file of the area of each function has its kernels.
type scalars struct{}

// scalarKernels holds the kernel of each signature of the scalar functions.
var scalarKernels = functions.ScalarKernels[scalarKernel](scalars{})

// compileScalar checks the call e of a scalar function, whose form is form,
// in the scope sc.
func (b *binder) compileScalar(form functions.Form, e *syntax.Call, sc *scope) (*Expr, error) {
	c, err := b.bindCall(form, e, sc)
	if err != nil {
		return nil, err
	}
	return scalarKernels.Of(c.sig)(c)
}

// LastInsertValue is the kernel of last_insert_value(<table>.<column>).
// This server does not run it.
func (scalars) LastInsertValue(functions.Signature) scalarKernel {
	return func(c *call) (*Expr, error) { return nil, notBuilt("this server does not run the function " + c.name) }
}

// callForm returns the form of the function f that the call e has: the form
// with * when e has *, and otherwise a form that takes DISTINCT when e has
// it, and the number of the arguments of e. It fails with SQL_SYNTAX at the
// call when f has no such form.
func callForm(f functions.Function, e *syntax.Call) (functions.Form, error) {
	shaped := slices.DeleteFunc(f.Forms(), func(form functions.Form) bool {
		return form.Star() != e.Star || e.Distinct && !form.Distinct()
	})
	if len(shaped) == 0 {
		return functions.Form{}, shapeError(f.Name(), f.Kind() == functions.KindAggregate, e)
	}
	for _, form := range shaped {
		if arityOf(form).takes(len(e.Args)) {
			return form, nil
		}
	}
	return functions.Form{}, countError(f.Name(), len(e.Args), arityOf(shaped[0]).String(), e.Pos())
}

// shapeError returns the SQL_SYNTAX error of the call e of the function
// name, which has * or DISTINCT where the function takes neither. aggregate
// is true for an aggregate function, which takes them in some forms.
func shapeError(name string, aggregate bool, e *syntax.Call) error {
	var msg string
	switch {
	case !aggregate:
		msg = fmt.Sprintf("the function %s takes no * and no DISTINCT; only an aggregate function takes them", name)
	case e.Star:
		msg = fmt.Sprintf("the function %s takes no *", name)
	default:
		msg = fmt.Sprintf("the function %s takes no DISTINCT", name)
	}
	//msgcheck:allow the name is the name of a function of the DB, a constant of the list
	return at(dberr.New(reasons.SqlSyntax, msg), e.Pos())
}

// countError returns the SQL_SYNTAX error of a call, at the offset pos, of
// the function name with n arguments, where the function takes takes: the
// grammar of the function has no such call.
func countError(name string, n int, takes string, pos int) error {
	//msgcheck:allow the name is the name of a function of the DB, and takes says a number of arguments
	return at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the call of the function %s has %d arguments, and the function takes %s", name, n, takes)), pos)
}

// arity is the numbers of the arguments that the parameters of a form take:
// fixed parameters, and then optional ones or a group that repeats.
type arity struct {
	fixed, optional, group int
}

// arityOf returns the arity of the form.
func arityOf(form functions.Form) arity {
	var a arity
	for _, p := range form.Params() {
		switch {
		case p.Optional():
			a.optional++
		case p.Variadic():
			a.group++
		default:
			a.fixed++
		}
	}
	return a
}

// takes reports whether a call can have n arguments.
func (a arity) takes(n int) bool {
	if a.group > 0 {
		return n >= a.fixed && (n-a.fixed)%a.group == 0
	}
	return n >= a.fixed && n <= a.fixed+a.optional
}

// param returns the index of the parameter of the argument i.
func (a arity) param(i int) int {
	if a.group == 0 || i < a.fixed {
		return i
	}
	return a.fixed + (i-a.fixed)%a.group
}

// String says the numbers of the arguments that a call can have.
func (a arity) String() string {
	switch {
	case a.group == 1:
		return fmt.Sprintf("%d or more", a.fixed)
	case a.group > 1 && a.fixed == 0:
		return fmt.Sprintf("groups of %d", a.group)
	case a.group > 1:
		return fmt.Sprintf("%d, and then groups of %d", a.fixed, a.group)
	case a.optional > 0:
		return fmt.Sprintf("%d to %d", a.fixed, a.fixed+a.optional)
	}
	return fmt.Sprint(a.fixed)
}

// call is a call of a function after its check.
type call struct {
	// name is the name of the function, and at the offset of the call.
	name string
	at   int
	// sig is the signature of the call.
	sig functions.Signature
	// args holds the arguments in their order, and written holds them as
	// the statement writes them. An argument that is a name, and not an
	// expression, is nil in args.
	args    []*Expr
	written []syntax.Expr
	// lenient holds, for each argument, whether it can be NULL without
	// making the value of the call NULL.
	lenient []bool
	// typ is the type of the result that the signature gives. expr makes it
	// Nullable when an argument that is not lenient can be NULL.
	typ types.Type
}

// bindCall checks the arguments of the call e of a function, whose form is
// form, in the scope sc, chooses the signature of the call, and gives the
// call the type of its result. An argument that has the type of its
// parameter in no signature left fails with TYPE_MISMATCH at the argument.
// A literal argument takes the type that every signature left gives its
// parameter.
func (b *binder) bindCall(form functions.Form, e *syntax.Call, sc *scope) (*call, error) {
	n := len(e.Args)
	c := &call{name: form.Function().Name(), at: e.Pos(), args: make([]*Expr, n), written: e.Args, lenient: make([]bool, n)}
	a := arityOf(form)
	sigs := form.Signatures()
	done := make([]bool, n)
	for i := range n {
		if !done[i] {
			if err := b.compileArgument(c, a, sigs, i, sc, done); err != nil {
				return nil, err
			}
		}
		var err error
		if sigs, err = c.check(a, sigs, i); err != nil {
			return nil, err
		}
	}
	c.sig = sigs[0]
	params := c.sig.Args()
	ts := make([]types.Type, n)
	for i, x := range c.args {
		c.lenient[i] = argTypeOf(params[a.param(i)]).lenient
		if x != nil {
			ts[i] = x.typ.NonNull()
		}
	}
	// The signature of a table function has no result: its result is rows.
	r, ok := c.sig.Result()
	if !ok {
		return c, nil
	}
	var err error
	c.typ, err = resultType(r, ts, c)
	return c, err
}

// shared returns the type that each signature of sigs gives the parameter p,
// or the type of an expression that expects nothing when they differ.
func shared(sigs []functions.Signature, p int) argType {
	first := sigs[0].Args()[p]
	for _, s := range sigs[1:] {
		if s.Args()[p] != first {
			return argType{}
		}
	}
	return argTypeOf(first)
}

// compileArgument reads the argument i of c, where the signatures sigs are
// left, in the scope sc, and marks it in done. When i is the first argument,
// and the type of the parameter of another argument comes from the first
// argument, it reads that argument too: the two are checked as the operands
// of a comparison, the one of the lower rank first, and the other expects
// its type, unless both are literals that take their types from their
// place.
func (b *binder) compileArgument(c *call, a arity, sigs []functions.Signature, i int, sc *scope, done []bool) error {
	t := shared(sigs, a.param(i))
	var err error
	done[i] = true
	if i == 0 {
		for j := 1; j < len(c.written); j++ {
			if tj := shared(sigs, a.param(j)); tj.lead != nil {
				done[j] = true
				return b.compilePair(c, t, tj, j, sc)
			}
		}
	}
	c.args[i], err = b.readArgument(t, c.written[i], sc, t.expects(c.first()))
	return err
}

// compilePair reads the first argument of c, of the type t, and the argument
// j, of the type tj, which comes from the first argument.
func (b *binder) compilePair(c *call, t, tj argType, j int, sc *scope) error {
	e0, ej := c.written[0], c.written[j]
	var err error
	if rank(e0) <= rank(ej) {
		if c.args[0], err = b.readArgument(t, e0, sc, t.expects(types.Type{})); err != nil {
			return err
		}
		var want expect
		if rank(e0) != takesAll {
			want = tj.expects(c.args[0].typ)
		}
		c.args[j], err = b.readArgument(tj, ej, sc, want)
		return err
	}
	if c.args[j], err = b.readArgument(tj, ej, sc, expect{}); err != nil {
		return err
	}
	c.args[0], err = b.readArgument(t, e0, sc, tj.lead(c.args[j].typ))
	return err
}

// readArgument reads the argument e, of the type t, in the scope sc, where
// a literal expects want. It returns nil for an argument that is a name, and
// for an argument that is no integer literal where the type takes one.
func (b *binder) readArgument(t argType, e syntax.Expr, sc *scope, want expect) (*Expr, error) {
	switch t.read {
	case readName:
		return nil, nil
	case readInteger:
		return integerLiteral(e)
	case readExpr:
	}
	return b.compileAs(e, sc, want)
}

// first returns the type of the first argument of c, or the type of NULL
// alone when it has none yet.
func (c *call) first() types.Type {
	if len(c.args) == 0 || c.args[0] == nil {
		return types.Type{}
	}
	return c.args[0].typ
}

// check returns the signatures of sigs whose parameter takes the argument i
// of c. NULL alone takes every parameter. It fails with TYPE_MISMATCH at the
// argument when no signature takes it, with what the signatures take there.
func (c *call) check(a arity, sigs []functions.Signature, i int) ([]functions.Signature, error) {
	x := c.args[i]
	if x != nil && isNull(x.typ) {
		return sigs, nil
	}
	first := c.first()
	var kept []functions.Signature
	var texts []string
	why := ""
	for _, s := range sigs {
		t := argTypeOf(s.Args()[a.param(i)])
		ok, w := t.takes(x, first)
		if ok {
			kept = append(kept, s)
			continue
		}
		if text := t.text(first); !slices.Contains(texts, text) {
			texts = append(texts, text)
		}
		if why == "" {
			why = w
		}
	}
	if len(kept) > 0 {
		return kept, nil
	}
	msg := fmt.Sprintf("the function %s takes %s as its argument %d", c.name, orList(texts), i+1)
	if x != nil {
		msg += fmt.Sprintf(", and the argument has the type %s", x.typ)
	}
	if why != "" {
		msg += ": " + why
	}
	return nil, mismatch(c.written[i].Pos(), msg)
}

// orList returns the words ws joined as alternatives: "a", "a or b", or
// "a, b, or c".
func orList(ws []string) string {
	switch len(ws) {
	case 1:
		return ws[0]
	case 2:
		return ws[0] + " or " + ws[1]
	}
	return strings.Join(ws[:len(ws)-1], ", ") + ", or " + ws[len(ws)-1]
}

// valueFunc computes the value of a call from the values vs of its
// arguments, in the environment env. The value of a lenient argument can be
// NULL, and the value of an argument that is a name is NULL.
type valueFunc func(vs []types.Value, env *Env) (types.Value, error)

// expr returns the expression of the call c whose value f computes. It
// evaluates each argument in their order. Its value is NULL, without f, when
// an argument that is not lenient is NULL, and its type is then Nullable.
func (c *call) expr(f valueFunc) *Expr {
	typ := c.typ
	var operands []*Expr
	for i, x := range c.args {
		if x == nil {
			continue
		}
		operands = append(operands, x)
		if !c.lenient[i] && isNullable(x.typ) && !isNull(typ) {
			// The results of the scalar functions can be Nullable.
			typ, _ = types.NullableOf(typ.NonNull())
		}
	}
	args, lenient := c.args, c.lenient
	return newExpr(typ, func(row []types.Value, env *Env) (types.Value, error) {
		vs := make([]types.Value, len(args))
		null := false
		for i, x := range args {
			if x == nil {
				continue
			}
			v, err := x.eval(row, env)
			if err != nil {
				return types.Value{}, err
			}
			vs[i] = v
			null = null || v.IsNull() && !lenient[i]
		}
		if null {
			return types.Null(), nil
		}
		return f(vs, env)
	}, operands...)
}

// argRead is how a call reads an argument.
type argRead uint8

const (
	// readExpr reads an expression.
	readExpr argRead = iota
	// readInteger reads an integer literal, whose value is known before the
	// statement runs: a constant of INT64.
	readInteger
	// readName reads a name, which the kernel of the signature reads.
	readName
)

// argType is what the type of a parameter does to its argument: how the
// call reads it, what a literal there expects, and which types it takes.
type argType struct {
	read argRead
	// want returns what a literal argument expects, where the first
	// argument has the type first. It is nil when a literal expects
	// nothing.
	want func(first types.Type) expect
	// lead returns what a literal first argument expects, where the
	// argument has the type t. It is nil when the type of the parameter
	// does not come from the first argument.
	lead func(t types.Type) expect
	// check reports whether the parameter takes the argument x, which is
	// not NULL alone, where the first argument has the type first. why says
	// what the type of x lacks, or is "". It is nil for a parameter that
	// takes every argument.
	check func(x *Expr, first types.Type) (ok bool, why string)
	// text says what the parameter takes, where the first argument has the
	// type first.
	text func(first types.Type) string
	// lenient is true when a NULL argument does not make the value of the
	// call NULL.
	lenient bool
}

// expects returns what a literal argument expects, where the first argument
// has the type first.
func (t argType) expects(first types.Type) expect {
	if t.want == nil {
		return expect{}
	}
	return t.want(first)
}

// takes reports whether the parameter takes the argument x, as check does.
func (t argType) takes(x *Expr, first types.Type) (bool, string) {
	if t.check == nil {
		return true, ""
	}
	return t.check(x, first)
}

// argTypeOf returns what the type a of a parameter does to its argument. A
// literal takes a type of the list without arguments, and a number takes a
// DECIMAL with its own digits.
func argTypeOf(a sqltypes.Arg) argType {
	if t, ok := a.Type(); ok {
		k := kindOf(t)
		var want expect
		switch {
		case k == types.Decimal:
			// A DECIMAL of any digits: 38 digits and a scale of 0, with the
			// digits of the number.
			want.t, _ = types.DecimalOf(decimal.MaxDigits, 0)
			want.compare = true
		case !k.Composite():
			want.t = types.Of(k)
		}
		return argType{
			want:  func(types.Type) expect { return want },
			check: func(x *Expr, _ types.Type) (bool, string) { return x.typ.Kind() == k, "" },
			text:  func(types.Type) string { return t.Name() },
		}
	}
	rule, _ := a.Rule()
	switch rule {
	case sqltypes.ArgRuleAny:
		return argType{text: func(types.Type) string { return "a value of any type" }}
	case sqltypes.ArgRuleEquality:
		return argType{
			check: func(x *Expr, _ types.Type) (bool, string) { return sqlType(x.typ.Kind()).Equality(), "" },
			text:  func(types.Type) string { return "a value of a type that = compares" },
		}
	case sqltypes.ArgRuleOrder:
		return argType{
			check: func(x *Expr, _ types.Type) (bool, string) { return sqlType(x.typ.Kind()).Order(), "" },
			text:  func(types.Type) string { return "a value of a type with an order" },
		}
	case sqltypes.ArgRuleIntegerLiteral:
		return argType{
			read:  readInteger,
			check: func(x *Expr, _ types.Type) (bool, string) { return x != nil, "" },
			text:  func(types.Type) string { return "an integer literal" },
		}
	case sqltypes.ArgRuleElement:
		// The element is compared with the elements, and is not stored, so
		// a number keeps its own digits, as in a comparison.
		return argType{
			want: func(first types.Type) expect {
				if first.Kind() != types.Array {
					return expect{}
				}
				return expect{t: first.Elem(), compare: true}
			},
			lead: func(t types.Type) expect {
				if elem := t.NonNull(); elem.Complete() && types.CheckElement(elem) == nil {
					if arr, err := types.ArrayOf(elem); err == nil {
						return expect{t: arr, compare: true}
					}
				}
				return expect{}
			},
			check: func(x *Expr, first types.Type) (bool, string) {
				return first.Kind() != types.Array || alike(first.Elem(), x.typ), ""
			},
			text: func(first types.Type) string {
				if first.Kind() != types.Array {
					return "an element of its argument 1"
				}
				return fmt.Sprintf("%s, the type of the elements of its argument 1", first.Elem())
			},
		}
	case sqltypes.ArgRuleSameArray:
		return argType{
			want: func(first types.Type) expect { return expect{t: first, compare: true} },
			lead: func(t types.Type) expect { return expect{t: t, compare: true} },
			check: func(x *Expr, first types.Type) (bool, string) {
				return x.typ.Kind() == types.Array && alike(first, x.typ), ""
			},
			text: func(first types.Type) string {
				if first.Kind() != types.Array {
					return "an Array"
				}
				return fmt.Sprintf("%s, the type of its argument 1", first)
			},
		}
	case sqltypes.ArgRuleJsonValue:
		// cast.AppendJSON gives the value of JSON of the argument: NULL is
		// the null of JSON.
		return argType{
			check: func(x *Expr, _ types.Type) (bool, string) {
				why := noJSON(x.typ)
				return why == "", why
			},
			text:    func(types.Type) string { return "a value with a value of JSON" },
			lenient: true,
		}
	case sqltypes.ArgRuleColumn, sqltypes.ArgRuleConsumer, sqltypes.ArgRuleStream:
		return argType{read: readName, text: func(types.Type) string { return "a name" }}
	}
	panic(fmt.Sprintf("bind: the parameter has the rule %d, which is no rule of the list", rule))
}

// integerLiteral returns the constant of INT64 of the integer literal e,
// with an optional sign -. It returns nil when e is no integer literal, and
// fails with VALUE_OUT_OF_RANGE when INT64 does not hold the number.
func integerLiteral(e syntax.Expr) (*Expr, error) {
	l, _ := e.(*syntax.Literal)
	negative := false
	if u, ok := e.(*syntax.Unary); ok {
		l, negative = negativeNumber(u)
	}
	if l == nil || l.Kind != syntax.LiteralInt {
		return nil, nil
	}
	return literal(l, negative, expect{t: types.Of(types.Int64)})
}

// resultType returns the type of the result r of a function or an operator
// whose arguments or operands have the types ts, none of them Nullable. A
// rule that reads an argument as the statement writes it reads it from the
// call c, which is nil for an operator.
func resultType(r sqltypes.Result, ts []types.Type, c *call) (types.Type, error) {
	t, err := baseType(r, ts, c)
	if err != nil || !r.Nullable() || isNull(t) {
		return t, err
	}
	// The results that the lists give as Nullable can be Nullable.
	t, _ = types.NullableOf(t)
	return t, nil
}

// baseType returns the type of the result r, before Nullable, where the
// arguments or the operands have the types ts.
func baseType(r sqltypes.Result, ts []types.Type, c *call) (types.Type, error) {
	if t, ok := r.Type(); ok {
		return typeOf(t), nil
	}
	rule, _ := r.Rule()
	switch rule {
	case sqltypes.ResultRuleArgument, sqltypes.ResultRuleTimestampOfFirst:
		// A TIMESTAMP keeps its time zone.
		return ts[0], nil
	case sqltypes.ResultRuleRound:
		return c.scaleType()
	case sqltypes.ResultRuleSum:
		return decimalType(ts[0].Scale()), nil
	case sqltypes.ResultRuleAvg:
		if ts[0].Kind() == types.Float64 {
			return ts[0], nil
		}
		// The scale of an integer is 0.
		return decimalType(max(ts[0].Scale(), quotientScale)), nil
	case sqltypes.ResultRuleColumn:
		return types.Type{}, notBuilt("this server does not run the function " + c.name)
	case sqltypes.ResultRuleDecimalAdd:
		return decimalType(max(ts[0].Scale(), ts[1].Scale())), nil
	case sqltypes.ResultRuleDecimalMultiply:
		return decimalType(min(ts[0].Scale()+ts[1].Scale(), decimal.MaxDigits)), nil
	case sqltypes.ResultRuleDecimalDivide:
		return decimalType(max(ts[0].Scale(), ts[1].Scale(), quotientScale)), nil
	}
	panic(fmt.Sprintf("bind: the result has the rule %d, which is no rule of the list", rule))
}

// quotientScale is the least scale of a DECIMAL quotient, of / and of avg.
const quotientScale = 9

// decimalType returns DECIMAL(38, s), for a scale s from 0 to 38.
func decimalType(s int) types.Type {
	t, _ := types.DecimalOf(decimal.MaxDigits, s)
	return t
}

// scaleType returns DECIMAL(38, s), where s is the integer literal of the
// argument 2 of c. s is from 0 to 38, as the type depends on it. Another
// number fails with VALUE_OUT_OF_RANGE.
func (c *call) scaleType() (types.Type, error) {
	v, err := c.args[1].eval(nil, nil)
	if err != nil {
		return types.Type{}, err
	}
	if s := v.AsInt64(); s >= 0 && s <= decimal.MaxDigits {
		return decimalType(int(s)), nil
	}
	//msgcheck:allow the name is the name of a function of the DB, and the offset and the limit are numbers
	return types.Type{}, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the scale of the function %s at the offset %d is out of the range 0 to %d", c.name, c.written[1].Pos(), decimal.MaxDigits))
}
