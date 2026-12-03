package bind

import (
	"cmp"
	"fmt"
	"hash/maphash"
	"slices"
	"sort"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The parts of the values of an Array, a Struct, and a Map: the subscript
// [i] of an Array and [k] of a Map, the fields of a Struct, and the
// functions of the arrays.
//
// An Array and a Map have no NULL. Where a part has no value, such as a
// missing key, the part is NULL, or the empty value when it is an Array or
// a Map: types.NullOf gives it. NULL alone has NULL parts.

func init() {
	register(
		function{name: "has", compile: compileHas},
		function{name: "has_all", compile: compileHasAll},
		function{name: "has_any", compile: compileHasAny},
		function{name: "length", compile: compileLength},
	)
}

// orNone returns the type of a value of the type t, or of the value of t
// that has nothing: Nullable(t) for a type that Nullable can hold, and t
// for a Nullable type, an Array, and a Map. A type with a part without a
// type, of a parameter, stays t, as Nullable takes only whole types.
func orNone(t types.Type) types.Type {
	if t.Complete() && types.CheckNullable(t) == nil {
		t, _ = types.NullableOf(t)
	}
	return t
}

// indexRule returns the rule of the postfix operator []: [i] of an Array,
// and [k] of a Map.
func indexRule() (postfixRule, error) { return index, nil }

// index checks the step s, [i] or [k], after a value of the type t.
func index(b *binder, t types.Type, s syntax.Step, sc *scope) (foldStep, types.Type, error) {
	// The other kinds have no [].
	//exhaustive:ignore
	switch t.Kind() {
	case types.Array:
		return b.element(t, s, sc)
	case types.Map:
		return b.entry(t, s, sc)
	case 0:
		y, err := b.compile(s.Y, sc)
		if err != nil {
			return foldStep{}, types.Type{}, err
		}
		return foldStep{y: y, apply: func(types.Value, types.Value, *Env) (types.Value, error) { return types.Null(), nil }}, types.Type{}, nil
	}
	return foldStep{}, types.Type{}, mismatch(s.At, fmt.Sprintf("the operator [] takes an Array or a Map, and its operand has the type %s", t))
}

// element checks the subscript [i] of an Array of the type t. i is an
// INT64, and counts from 1. A NULL i gives the element that has nothing.
func (b *binder) element(t types.Type, s syntax.Step, sc *scope) (foldStep, types.Type, error) {
	i, err := b.compileAs(s.Y, sc, expect{t: types.Of(types.Int64)})
	if err != nil {
		return foldStep{}, types.Type{}, err
	}
	if !isNull(i.typ) && i.typ.Kind() != types.Int64 {
		return foldStep{}, types.Type{}, mismatch(s.Y.Pos(), fmt.Sprintf("the subscript of an Array has the type %s, and this subscript has the type %s", types.Int64, i.typ))
	}
	typ := t.Elem()
	if i.typ.Nullable() || isNull(i.typ) {
		typ = orNone(typ)
	}
	at := s.At
	return foldStep{y: i, apply: func(v, w types.Value, _ *Env) (types.Value, error) {
		if w.IsNull() {
			return types.NullOf(typ), nil
		}
		elems := v.Elems()
		if n := w.AsInt64(); n >= 1 && n <= int64(len(elems)) {
			return elems[n-1], nil
		}
		return types.Value{}, dberr.New(reasons.ValueOutOfRange, fmt.Sprintf("the subscript of the [] at the offset %d is out of the range of the Array; a subscript is from 1 to the number of the elements", at))
	}}, typ, nil
}

// entry checks the key [k] of a Map of the type t. k has the type of the
// keys. A missing key, and a NULL k, give the value that has nothing.
func (b *binder) entry(t types.Type, s syntax.Step, sc *scope) (foldStep, types.Type, error) {
	// k is compared with the keys and is not stored, so a number keeps its
	// own digits, as in a comparison.
	k, err := b.compileAs(s.Y, sc, expect{t: t.Key(), compare: true})
	if err != nil {
		return foldStep{}, types.Type{}, err
	}
	if !isNull(k.typ) && !alike(t.Key(), k.typ) {
		return foldStep{}, types.Type{}, mismatch(s.Y.Pos(), fmt.Sprintf("the key has the type %s, and the Map has keys of the type %s", k.typ, t.Key()))
	}
	typ := orNone(t.Value())
	return foldStep{y: k, apply: func(v, w types.Value, _ *Env) (types.Value, error) {
		if !w.IsNull() {
			// The entries are in the order of their keys.
			n := v.Entries()
			i := sort.Search(n, func(i int) bool {
				key, _ := v.Entry(i)
				return types.Compare(key, w) >= 0
			})
			if i < n {
				if key, value := v.Entry(i); types.Compare(key, w) == 0 {
					return value, nil
				}
			}
		}
		return types.NullOf(typ), nil
	}}, typ, nil
}

// fieldRule is the rule of the postfix operator .name: the field of a
// Struct.
func fieldRule(_ *binder, t types.Type, s syntax.Step, _ *scope) (foldStep, types.Type, error) {
	read, typ, err := field(t, s.Name)
	if err != nil {
		return foldStep{}, types.Type{}, err
	}
	return foldStep{apply: func(v, _ types.Value, _ *Env) (types.Value, error) { return read(v), nil }}, typ, nil
}

// field returns the function that reads the field name from a value of the
// type t, a Struct, and the type of the field. A field of a Nullable Struct
// has the type that orNone gives, and a NULL Struct gives the field that
// has nothing. The field of NULL alone is NULL alone. A name that the type
// does not have fails with TYPE_MISMATCH: a field is a part of the type,
// not an object of the catalog.
func field(t types.Type, name *syntax.Ident) (func(types.Value) types.Value, types.Type, error) {
	// The other kinds have no field.
	//exhaustive:ignore
	switch t.Kind() {
	case 0:
		return func(types.Value) types.Value { return types.Null() }, types.Type{}, nil
	case types.Struct:
	default:
		return nil, types.Type{}, mismatch(name.At, fmt.Sprintf("the operator . takes a Struct, and its operand has the type %s", t))
	}
	for i, f := range t.Fields() {
		if f.Name != name.Name {
			continue
		}
		typ := f.Type
		if t.Nullable() {
			typ = orNone(typ)
		}
		return func(v types.Value) types.Value {
			if v.IsNull() {
				return types.NullOf(typ)
			}
			return v.Fields()[i]
		}, typ, nil
	}
	return nil, types.Type{}, mismatch(name.At, fmt.Sprintf("the type %s has no field %s", t, name.Name))
}

// arguments returns the arguments of the call e of a function that takes n
// arguments. Another number fails with SQL_SYNTAX: the grammar of the
// function has no such call.
func arguments(e *syntax.Call, n int) ([]syntax.Expr, error) {
	if len(e.Args) != n {
		//msgcheck:allow the name of a function is a name in the text of the statement, which the rule allows
		return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the call of the function %s has %d arguments, and the function takes %d", lowerASCII(e.Name.Name), len(e.Args), n)), e.Pos())
	}
	return e.Args, nil
}

// arrayArgument checks that the argument x of the function name, at the
// position pos and written by e, is an Array or NULL alone.
func arrayArgument(name string, pos int, x *Expr, e syntax.Expr) error {
	if isNull(x.typ) || x.typ.Kind() == types.Array {
		return nil
	}
	return mismatch(e.Pos(), fmt.Sprintf("the function %s takes an Array as its argument %d, and the argument has the type %s", name, pos, x.typ))
}

// compileLength checks length(arr): the number of the elements of the
// Array arr.
func compileLength(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	args, err := arguments(e, 1)
	if err != nil {
		return nil, err
	}
	arr, err := b.compile(args[0], sc)
	if err != nil {
		return nil, err
	}
	if err := arrayArgument("length", 1, arr, args[0]); err != nil {
		return nil, err
	}
	return newExpr(scalar(types.Int64, isNull(arr.typ)), func(row []types.Value, env *Env) (types.Value, error) {
		v, err := arr.eval(row, env)
		if err != nil || v.IsNull() {
			return v, err
		}
		return types.Int64Value(int64(len(v.Elems()))), nil
	}, arr), nil
}

// The functions has, has_any, and has_all find a value in an Array as
// IS NOT DISTINCT FROM does: a Struct whose field is NULL is the same as a
// Struct with NULL in that field. So they give TRUE or FALSE, and never
// UNKNOWN for the NULL fields of the elements. They return NULL only for a
// NULL argument.

// compileHas checks has(arr, x): whether the Array arr has the value x.
func compileHas(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	args, err := arguments(e, 2)
	if err != nil {
		return nil, err
	}
	arr, x, err := b.hasArguments(args[0], args[1], sc)
	if err != nil {
		return nil, err
	}
	if err := arrayArgument("has", 1, arr, args[0]); err != nil {
		return nil, err
	}
	if !isNull(arr.typ) && !isNull(x.typ) && !alike(arr.typ.Elem(), x.typ) {
		return nil, mismatch(args[1].Pos(), fmt.Sprintf("the function has takes an element of its Array as its argument 2: the Array has elements of the type %s, and the argument has the type %s", arr.typ.Elem(), x.typ))
	}
	nullable := isNull(arr.typ) || isNull(x.typ) || x.typ.Nullable()
	return newExpr(scalar(types.Bool, nullable), func(row []types.Value, env *Env) (types.Value, error) {
		a, err := arr.eval(row, env)
		if err != nil {
			return types.Value{}, err
		}
		y, err := x.eval(row, env)
		if err != nil {
			return types.Value{}, err
		}
		if a.IsNull() || y.IsNull() {
			return types.Null(), nil
		}
		if err := env.step(a.Len() + y.Len()); err != nil {
			return types.Value{}, err
		}
		return types.BoolValue(slices.ContainsFunc(a.Elems(), func(v types.Value) bool { return types.Equal(v, y) })), nil
	}, arr, x), nil
}

// hasArguments checks the arguments arr and x of has. As the operands of a
// comparison, the argument of the lower rank is checked first: x expects
// the type of the elements of arr, or arr expects an Array of the type of x.
func (b *binder) hasArguments(arrExpr, xExpr syntax.Expr, sc *scope) (*Expr, *Expr, error) {
	if rank(arrExpr) <= rank(xExpr) {
		arr, err := b.compile(arrExpr, sc)
		if err != nil {
			return nil, nil, err
		}
		var want expect
		if arr.typ.Kind() == types.Array && rank(arrExpr) != takesAll {
			want = expect{t: arr.typ.Elem(), compare: true}
		}
		x, err := b.compileAs(xExpr, sc, want)
		return arr, x, err
	}
	x, err := b.compile(xExpr, sc)
	if err != nil {
		return nil, nil, err
	}
	var want expect
	if elem := x.typ.NonNull(); elem.Complete() && types.CheckElement(elem) == nil {
		if t, err := types.ArrayOf(elem); err == nil {
			want = expect{t: t, compare: true}
		}
	}
	arr, err := b.compileAs(arrExpr, sc, want)
	return arr, x, err
}

// compileHasAny checks has_any(arr, xs): whether the Array arr has one of
// the elements of the Array xs. It is FALSE for an empty xs.
func compileHasAny(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	return b.compileHasSome(e, sc, "has_any", false)
}

// compileHasAll checks has_all(arr, xs): whether the Array arr has every
// element of the Array xs. It is TRUE for an empty xs.
func compileHasAll(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	return b.compileHasSome(e, sc, "has_all", true)
}

// compileHasSome checks the call e of the function name: has_all when all
// is true, and has_any otherwise. Its arguments are two Arrays of one type,
// as the operands of a comparison.
func (b *binder) compileHasSome(e *syntax.Call, sc *scope, name string, all bool) (*Expr, error) {
	args, err := arguments(e, 2)
	if err != nil {
		return nil, err
	}
	arr, xs, err := b.operands(args[0], args[1], sc)
	if err != nil {
		return nil, err
	}
	for i, x := range []*Expr{arr, xs} {
		if err := arrayArgument(name, i+1, x, args[i]); err != nil {
			return nil, err
		}
	}
	if !isNull(arr.typ) && !isNull(xs.typ) && !alike(arr.typ, xs.typ) {
		return nil, mismatch(args[1].Pos(), fmt.Sprintf("the function %s takes two Arrays with elements of one type, and its arguments have the types %s and %s", name, arr.typ, xs.typ))
	}
	return newExpr(scalar(types.Bool, isNull(arr.typ) || isNull(xs.typ)), func(row []types.Value, env *Env) (types.Value, error) {
		a, err := arr.eval(row, env)
		if err != nil {
			return types.Value{}, err
		}
		ys, err := xs.eval(row, env)
		if err != nil {
			return types.Value{}, err
		}
		if a.IsNull() || ys.IsNull() {
			return types.Null(), nil
		}
		if err := env.step(a.Len() + ys.Len()); err != nil {
			return types.Value{}, err
		}
		has, err := hasSome(a.Elems(), ys.Elems(), all, env)
		if err != nil {
			return types.Value{}, err
		}
		return types.BoolValue(has), nil
	}, arr, xs), nil
}

// hasSome reports whether vs has every value of ys, when all is true, or
// one of them. It finds each value of ys among vs by its hash, so that its
// time grows with the sum of the lengths, and not with their product, unless
// many values have one hash. It counts each comparison in the account of
// env, and stops with its error.
func hasSome(vs, ys []types.Value, all bool, env *Env) (bool, error) {
	if len(ys) == 0 {
		return all, nil
	}
	ix := indexValues(vs)
	for _, y := range ys {
		has, err := ix.has(y, env)
		if err != nil {
			return false, err
		}
		if has != all {
			return !all, nil
		}
	}
	return all, nil
}

// hashSeed is the seed of the hashes of valueIndex. The seed changes only
// the time of a lookup, and not its result.
var hashSeed = maphash.MakeSeed()

// valueIndex finds a value in a list of values: it holds the hash of each
// value with its position, in the order of the hashes, and compares a value
// only with the values of its hash.
type valueIndex struct {
	values []types.Value
	hashes []hashedValue
}

// hashedValue is the hash of the value at the position at of a list.
type hashedValue struct {
	hash uint64
	at   int
}

// indexValues returns the index of the values vs.
func indexValues(vs []types.Value) valueIndex {
	hashes := make([]hashedValue, len(vs))
	for i, v := range vs {
		hashes[i] = hashedValue{hash: hashOf(v), at: i}
	}
	slices.SortFunc(hashes, func(a, b hashedValue) int { return cmp.Compare(a.hash, b.hash) })
	return valueIndex{values: vs, hashes: hashes}
}

// has reports whether the index has a value that types.Equal finds equal
// to y. It counts each comparison in the account of env, and stops with its
// error: values that have one hash, such as Structs that differ only in a
// JSON field, which writes no hash of its content, make a long loop.
func (ix valueIndex) has(y types.Value, env *Env) (bool, error) {
	h := hashOf(y)
	i, _ := slices.BinarySearchFunc(ix.hashes, h, func(e hashedValue, h uint64) int { return cmp.Compare(e.hash, h) })
	for ; i < len(ix.hashes) && ix.hashes[i].hash == h; i++ {
		if err := env.Work.Pass(y.Len()); err != nil {
			return false, err
		}
		if types.Equal(ix.values[ix.hashes[i].at], y) {
			return true, nil
		}
	}
	return false, nil
}

// hashOf returns the hash of v.
func hashOf(v types.Value) uint64 {
	var h maphash.Hash
	h.SetSeed(hashSeed)
	types.WriteHash(&h, v)
	return h.Sum64()
}
