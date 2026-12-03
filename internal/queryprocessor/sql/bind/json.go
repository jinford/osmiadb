package bind

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/cast"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/jsonvalue"
)

// The operators and the functions of JSON. A document argument is a JSON,
// and a string literal there is a JSON literal. A path argument is a STRING
// that jsonvalue.ParsePath reads; a path that is not valid fails with
// INVALID_VALUE when the call is evaluated, as other errors of values do. A
// value argument of json_object, json_array, and json_set takes any type
// that has a value of JSON, and cast.AppendJSON gives that value: a NULL
// value is the null of JSON, and does not make the result NULL. A NULL
// document, path, key of ->, or candidate gives NULL.

func init() {
	register(
		function{name: "json_array", compile: compileJSONArray},
		function{name: "json_contains", compile: compileJSONContains},
		function{name: "json_exists", compile: compileJSONExists},
		function{name: "json_object", compile: compileJSONObject},
		function{name: "json_query", compile: compileJSONQuery},
		function{name: "json_remove", compile: compileJSONRemove},
		function{name: "json_set", compile: compileJSONSet},
		function{name: "json_value", compile: compileJSONValue},
	)
}

// jsonRule returns the rule of the postfix operator op: ->'k', which is
// json_query of the key k, or ->>'k', which is json_value of the key k.
// The key is the key itself, and not a path.
func jsonRule(op syntax.BinaryOp) (postfixRule, error) {
	name, read := "->", queryResult
	if op == syntax.OpJSONText {
		name, read = "->>", valueResult
	}
	typ := read("", false).typ
	return func(_ *binder, t types.Type, s syntax.Step, _ *scope) (foldStep, types.Type, error) {
		if !isNull(t) && t.Kind() != types.JSON {
			return foldStep{}, types.Type{}, mismatch(s.At, fmt.Sprintf("the operator %s takes a JSON, and its operand has the type %s", name, t))
		}
		// The parser takes only a string literal after the operator.
		path := jsonvalue.Path{{Key: s.Y.(*syntax.Literal).Text}}
		return foldStep{apply: func(v, _ types.Value, env *Env) (types.Value, error) {
			if v.IsNull() {
				return types.Null(), nil
			}
			if err := env.step(size(v)); err != nil {
				return types.Value{}, err
			}
			found, ok := jsonvalue.Find(v.AsJSON(), path)
			return read(found, ok).v, nil
		}}, typ, nil
	}, nil
}

// readResult is the value and the type of the result of a function that reads
// the value at a path.
type readResult struct {
	v   types.Value
	typ types.Type
}

// valueResult is the result of json_value: the text of the scalar found,
// and NULL for null, an object, an array, and no match.
func valueResult(found string, ok bool) readResult {
	r := readResult{typ: scalar(types.String, true)}
	if ok {
		if text, scalar := jsonvalue.Scalar(found); scalar {
			r.v = types.StringValue(text)
		}
	}
	return r
}

// queryResult is the result of json_query: the value found, and NULL for
// no match.
func queryResult(found string, ok bool) readResult {
	r := readResult{typ: scalar(types.JSON, true)}
	if ok {
		r.v = types.JSONValue(found)
	}
	return r
}

// jsonArgument checks the argument e at the position pos of the function
// name, which takes a JSON there. A string literal there is a JSON literal.
func (b *binder) jsonArgument(name string, pos int, e syntax.Expr, sc *scope) (*Expr, error) {
	x, err := b.compileAs(e, sc, expect{t: types.Of(types.JSON)})
	if err != nil {
		return nil, err
	}
	if !isNull(x.typ) && x.typ.Kind() != types.JSON {
		return nil, mismatch(e.Pos(), fmt.Sprintf("the function %s takes a JSON as its argument %d, and the argument has the type %s", name, pos, x.typ))
	}
	return x, nil
}

// stringArgument checks the argument e at the position pos of the function
// name, which takes a STRING there.
func (b *binder) stringArgument(name string, pos int, e syntax.Expr, sc *scope) (*Expr, error) {
	x, err := b.compileAs(e, sc, expect{t: types.Of(types.String)})
	if err != nil {
		return nil, err
	}
	if !isNull(x.typ) && x.typ.Kind() != types.String {
		return nil, mismatch(e.Pos(), fmt.Sprintf("the function %s takes a STRING as its argument %d, and the argument has the type %s", name, pos, x.typ))
	}
	return x, nil
}

// valueArgument checks the argument e at the position pos of the function
// name, which takes a value of any type that has a value of JSON.
func (b *binder) valueArgument(name string, pos int, e syntax.Expr, sc *scope) (*Expr, error) {
	x, err := b.compile(e, sc)
	if err != nil {
		return nil, err
	}
	if why := noJSON(x.typ); why != "" {
		return nil, mismatch(e.Pos(), fmt.Sprintf("the function %s takes a value with a value of JSON as its argument %d, and the argument has the type %s: %s", name, pos, x.typ, why))
	}
	return x, nil
}

// noJSON says why a value of the type t has no value of JSON, or returns
// "" when it has one. A part without a type, such as the elements of
// ARRAY[], has no value, so it needs none.
func noJSON(t types.Type) string {
	// The other kinds have no part, and have a value of JSON.
	//exhaustive:ignore
	switch t.Kind() {
	case types.Array:
		return noJSON(t.Elem())
	case types.Map:
		if k := t.Key().Kind(); k != 0 && k != types.String {
			return "only a Map with STRING keys has a value of JSON, an object"
		}
		return noJSON(t.Value())
	case types.Struct:
		for _, f := range t.Fields() {
			if f.Name == "" {
				return "the fields of the Struct have no names, the keys of the object"
			}
			if why := noJSON(f.Type); why != "" {
				return why
			}
		}
	}
	return ""
}

// pathArgument checks the path argument e at the position pos of the
// function name. It returns the expression of the path, and the function
// that reads its value. A string literal is read once, here, and its error
// waits for the evaluation, so that an expression that is not evaluated
// does not fail.
func (b *binder) pathArgument(name string, pos int, e syntax.Expr, sc *scope) (*Expr, func(types.Value) (jsonvalue.Path, error), error) {
	x, err := b.stringArgument(name, pos, e, sc)
	if err != nil {
		return nil, nil, err
	}
	of := fmt.Sprintf("the path of the function %s at the offset %d", name, e.Pos())
	read := func(v types.Value) (jsonvalue.Path, error) {
		p, perr := jsonvalue.ParsePath(v.AsString())
		if perr != nil {
			return nil, perr.DBError(of)
		}
		return p, nil
	}
	if l, ok := e.(*syntax.Literal); ok && l.Kind == syntax.LiteralString {
		p, err := read(types.StringValue(l.Text))
		return x, func(types.Value) (jsonvalue.Path, error) { return p, err }, nil
	}
	return x, read, nil
}

// nullable reports whether any of xs can be NULL.
func nullable(xs ...*Expr) bool {
	for _, x := range xs {
		if isNull(x.typ) || x.typ.Nullable() {
			return true
		}
	}
	return false
}

// evalAll evaluates xs in their order. It returns true when one is NULL.
func evalAll(row []types.Value, env *Env, xs ...*Expr) ([]types.Value, bool, error) {
	vs := make([]types.Value, len(xs))
	null := false
	for i, x := range xs {
		v, err := x.eval(row, env)
		if err != nil {
			return nil, false, err
		}
		vs[i] = v
		null = null || v.IsNull()
	}
	return vs, null, nil
}

// compileRead checks a call of a function that reads the value at a path:
// json_value, json_query, and json_exists. read gives the result from the
// value found. A result whose type is not Nullable is Nullable when an
// argument can be NULL.
func compileRead(name string, read func(found string, ok bool) readResult) func(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	return func(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
		args, err := arguments(e, 2)
		if err != nil {
			return nil, err
		}
		doc, err := b.jsonArgument(name, 1, args[0], sc)
		if err != nil {
			return nil, err
		}
		path, parse, err := b.pathArgument(name, 2, args[1], sc)
		if err != nil {
			return nil, err
		}
		typ := read("", false).typ
		if nullable(doc, path) {
			typ, _ = types.NullableOf(typ.NonNull())
		}
		return newExpr(typ, func(row []types.Value, env *Env) (types.Value, error) {
			vs, null, err := evalAll(row, env, doc, path)
			if err != nil || null {
				return types.Null(), err
			}
			if err := env.step(size(vs[0]) + size(vs[1])); err != nil {
				return types.Value{}, err
			}
			p, err := parse(vs[1])
			if err != nil {
				return types.Value{}, err
			}
			found, ok := jsonvalue.Find(vs[0].AsJSON(), p)
			return read(found, ok).v, nil
		}, doc, path), nil
	}
}

var (
	compileJSONValue = compileRead("json_value", valueResult)
	compileJSONQuery = compileRead("json_query", queryResult)
	// json_exists is TRUE when the path matches a value, also null.
	compileJSONExists = compileRead("json_exists", func(_ string, ok bool) readResult {
		return readResult{v: types.BoolValue(ok), typ: types.Of(types.Bool)}
	})
)

// compileJSONContains checks json_contains(doc, candidate): whether the
// document doc contains the document candidate. jsonvalue.Contains counts its
// work in the account of the statement.
func compileJSONContains(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	args, err := arguments(e, 2)
	if err != nil {
		return nil, err
	}
	doc, err := b.jsonArgument("json_contains", 1, args[0], sc)
	if err != nil {
		return nil, err
	}
	candidate, err := b.jsonArgument("json_contains", 2, args[1], sc)
	if err != nil {
		return nil, err
	}
	return newExpr(scalar(types.Bool, nullable(doc, candidate)), func(row []types.Value, env *Env) (types.Value, error) {
		vs, null, err := evalAll(row, env, doc, candidate)
		if err != nil || null {
			return types.Null(), err
		}
		in, err := jsonvalue.Contains(vs[0].AsJSON(), vs[1].AsJSON(), env.Work)
		if err != nil {
			return types.Value{}, err
		}
		return types.BoolValue(in), nil
	}, doc, candidate), nil
}

// textForm returns the text form of the value of JSON of v, a value of the
// type t: v itself for a JSON.
func textForm(v types.Value, t types.Type) (string, error) {
	if v.Kind() == types.JSON {
		return v.AsJSON(), nil
	}
	return cast.ToJSON(v, t)
}

// compileJSONSet checks json_set(doc, path, value): doc with value at the
// path.
func compileJSONSet(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	args, err := arguments(e, 3)
	if err != nil {
		return nil, err
	}
	doc, err := b.jsonArgument("json_set", 1, args[0], sc)
	if err != nil {
		return nil, err
	}
	path, parse, err := b.pathArgument("json_set", 2, args[1], sc)
	if err != nil {
		return nil, err
	}
	value, err := b.valueArgument("json_set", 3, args[2], sc)
	if err != nil {
		return nil, err
	}
	at := e.Pos()
	return newExpr(scalar(types.JSON, nullable(doc, path)), func(row []types.Value, env *Env) (types.Value, error) {
		vs, _, err := evalAll(row, env, doc, path, value)
		if err != nil || vs[0].IsNull() || vs[1].IsNull() {
			return types.Null(), err
		}
		if err := env.step(size(vs[0]) + size(vs[1]) + size(vs[2])); err != nil {
			return types.Value{}, err
		}
		p, err := parse(vs[1])
		if err != nil {
			return types.Value{}, err
		}
		text, err := textForm(vs[2], value.typ)
		if err != nil {
			return types.Value{}, err
		}
		out, perr := jsonvalue.Set(vs[0].AsJSON(), p, text)
		if perr != nil {
			return types.Value{}, perr.DBError(fmt.Sprintf("the function json_set at the offset %d cannot set the value: the path", at))
		}
		if err := checkComputed(access.BytesSize(len(out)), "the function json_set", at); err != nil {
			return types.Value{}, err
		}
		return types.JSONValue(out), nil
	}, doc, path, value), nil
}

// compileJSONRemove checks json_remove(doc, path): doc without the value at
// the path.
func compileJSONRemove(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	args, err := arguments(e, 2)
	if err != nil {
		return nil, err
	}
	doc, err := b.jsonArgument("json_remove", 1, args[0], sc)
	if err != nil {
		return nil, err
	}
	path, parse, err := b.pathArgument("json_remove", 2, args[1], sc)
	if err != nil {
		return nil, err
	}
	at := e.Pos()
	return newExpr(scalar(types.JSON, nullable(doc, path)), func(row []types.Value, env *Env) (types.Value, error) {
		vs, null, err := evalAll(row, env, doc, path)
		if err != nil || null {
			return types.Null(), err
		}
		if err := env.step(size(vs[0]) + size(vs[1])); err != nil {
			return types.Value{}, err
		}
		p, err := parse(vs[1])
		if err != nil {
			return types.Value{}, err
		}
		out, perr := jsonvalue.Remove(vs[0].AsJSON(), p)
		if perr != nil {
			return types.Value{}, perr.DBError(fmt.Sprintf("the function json_remove at the offset %d cannot remove the value: the path", at))
		}
		return types.JSONValue(out), nil
	}, doc, path), nil
}

// builder builds the text of the JSON that json_object or json_array
// returns, and checks its size after each part. It counts its work in the
// account of env: the bytes of each part, and of the text that it checks.
type builder struct {
	name string
	at   int
	buf  []byte
	env  *Env
}

// value appends the value of JSON of v, a value of the type t, and checks
// the size of the text so far.
func (bd *builder) value(v types.Value, t types.Type) error {
	n := len(bd.buf)
	bd.buf = cast.AppendJSON(bd.buf, v, t)
	if err := checkComputed(access.BytesSize(len(bd.buf)), "the function "+bd.name, bd.at); err != nil {
		return err
	}
	return bd.env.step(len(bd.buf) - n)
}

// done returns the JSON of the text, in its text form. It fails when the
// text nests objects and arrays deeper than the limit of JSON.
func (bd *builder) done() (types.Value, error) {
	if err := bd.env.step(len(bd.buf)); err != nil {
		return types.Value{}, err
	}
	text, perr := jsonvalue.Parse(string(bd.buf))
	if perr != nil {
		return types.Value{}, perr.DBError(fmt.Sprintf("the result of the function %s at the offset %d", bd.name, bd.at))
	}
	return types.JSONValue(text), nil
}

// compileJSONArray checks json_array(v1, ...): the array of the values.
func compileJSONArray(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	xs := make([]*Expr, len(e.Args))
	for i, a := range e.Args {
		x, err := b.valueArgument("json_array", i+1, a, sc)
		if err != nil {
			return nil, err
		}
		xs[i] = x
	}
	at := e.Pos()
	return newExpr(types.Of(types.JSON), func(row []types.Value, env *Env) (types.Value, error) {
		bd := builder{name: "json_array", at: at, buf: []byte{'['}, env: env}
		for i, x := range xs {
			v, err := x.eval(row, env)
			if err != nil {
				return types.Value{}, err
			}
			if i > 0 {
				bd.buf = append(bd.buf, ',')
			}
			if err := bd.value(v, x.typ); err != nil {
				return types.Value{}, err
			}
		}
		bd.buf = append(bd.buf, ']')
		return bd.done()
	}, xs...), nil
}

// compileJSONObject checks json_object(k1, v1, ...): the object of the
// keys and the values. A NULL key and a key that comes twice fail with
// INVALID_VALUE.
func compileJSONObject(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	if len(e.Args)%2 != 0 {
		return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the call of the function json_object has %d arguments, and the function takes pairs of a key and a value", len(e.Args))), e.Pos())
	}
	xs := make([]*Expr, len(e.Args))
	for i, a := range e.Args {
		var x *Expr
		var err error
		if i%2 == 0 {
			x, err = b.stringArgument("json_object", i+1, a, sc)
		} else {
			x, err = b.valueArgument("json_object", i+1, a, sc)
		}
		if err != nil {
			return nil, err
		}
		xs[i] = x
	}
	pos := e.Pos()
	return newExpr(types.Of(types.JSON), func(row []types.Value, env *Env) (types.Value, error) {
		bd := builder{name: "json_object", at: pos, buf: []byte{'{'}, env: env}
		keys := make(map[string]int, len(xs)/2)
		for i := 0; i < len(xs); i += 2 {
			k, err := xs[i].eval(row, env)
			if err != nil {
				return types.Value{}, err
			}
			if k.IsNull() {
				return types.Value{}, dberr.New(reasons.InvalidValue, fmt.Sprintf("the key of the argument %d of the function json_object at the offset %d is NULL; a key of an object is a string", i+1, pos))
			}
			if first, dup := keys[k.AsString()]; dup {
				return types.Value{}, dberr.New(reasons.InvalidValue, fmt.Sprintf("the keys of the arguments %d and %d of the function json_object at the offset %d are the same; an object has each key once", first, i+1, pos))
			}
			keys[k.AsString()] = i + 1
			v, err := xs[i+1].eval(row, env)
			if err != nil {
				return types.Value{}, err
			}
			if i > 0 {
				bd.buf = append(bd.buf, ',')
			}
			if err := bd.value(k, xs[i].typ); err != nil {
				return types.Value{}, err
			}
			bd.buf = append(bd.buf, ':')
			if err := bd.value(v, xs[i+1].typ); err != nil {
				return types.Value{}, err
			}
		}
		bd.buf = append(bd.buf, '}')
		return bd.done()
	}, xs...), nil
}
