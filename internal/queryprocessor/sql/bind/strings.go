package bind

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The functions of the strings and the bytes.
//
// A character is a Unicode code point. lower and upper map each character
// on its own, by the simple case mappings of the Unicode data of the
// package unicode, whose version is unicode.Version. They use no rule of a
// language, and never map one character to two.
//
// trim without its second argument removes the ASCII whitespace: the space
// (U+0020), the tab (U+0009), the line feed (U+000A), the vertical tab
// (U+000B), the form feed (U+000C), and the carriage return (U+000D). With
// its second argument, it removes each character of that string.
//
// Each function returns NULL when an argument is NULL, before it checks the
// values of the other arguments. So substring(NULL, 0) is NULL, and not an
// error.

func init() {
	register(
		function{name: "byte_length", compile: compileByteLength},
		function{name: "char_length", compile: compileCharLength},
		function{name: "lower", compile: compileLower},
		function{name: "substring", compile: compileSubstring},
		function{name: "trim", compile: compileTrim},
		function{name: "upper", compile: compileUpper},
	)
}

// asciiSpace holds the characters that trim removes without its second
// argument.
const asciiSpace = " \t\n\v\f\r"

// stringArgs compiles the arguments of the call e of the function name. It
// takes from least to len(kinds) arguments, and the argument i has the kind
// kinds[i]: a literal takes that type, and an argument of another type
// fails with TYPE_MISMATCH. NULL alone is an argument of any kind.
func (b *binder) stringArgs(e *syntax.Call, sc *scope, name string, least int, kinds ...types.Kind) ([]*Expr, error) {
	n := len(e.Args)
	if n < least || n > len(kinds) {
		want := fmt.Sprintf("%d to %d", least, len(kinds))
		if least == len(kinds) {
			want = fmt.Sprint(least)
		}
		//msgcheck:allow the name is the name of a function of the DB, a constant of the table
		return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the call of the function %s has %d arguments, and the function takes %s", name, n, want)), e.Pos())
	}
	xs := make([]*Expr, n)
	for i, arg := range e.Args {
		x, err := b.compileAs(arg, sc, expect{t: types.Of(kinds[i])})
		if err != nil {
			return nil, err
		}
		if !isNull(x.typ) && x.typ.Kind() != kinds[i] {
			return nil, mismatch(arg.Pos(), fmt.Sprintf("the function %s takes %s as its argument %d, and the argument has the type %s", name, kinds[i], i+1, x.typ))
		}
		xs[i] = x
	}
	return xs, nil
}

// anyNullable reports whether an expression with the operands xs can be NULL:
// an operand is NULL alone or has a Nullable type.
func anyNullable(xs []*Expr) bool {
	for _, x := range xs {
		if isNull(x.typ) || x.typ.Nullable() {
			return true
		}
	}
	return false
}

// stringCall returns the expression of a call whose arguments are xs and
// whose result has the kind k. f computes the result from the values of the
// arguments, none of which is NULL, in a time that grows with their sizes.
// The result is NULL when an argument is.
func stringCall(k types.Kind, xs []*Expr, f func(vs []types.Value) (types.Value, error)) *Expr {
	return newExpr(scalar(k, anyNullable(xs)), func(row []types.Value, env *Env) (types.Value, error) {
		vs := make([]types.Value, len(xs))
		null := false
		n := 0
		for i, x := range xs {
			v, err := x.eval(row, env)
			if err != nil {
				return types.Value{}, err
			}
			vs[i] = v
			null = null || v.IsNull()
			n += size(v)
		}
		if null {
			return types.Null(), nil
		}
		if err := env.step(n); err != nil {
			return types.Value{}, err
		}
		return f(vs)
	}, xs...)
}

// compileLower checks lower(s).
func compileLower(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	return b.compileCaseMapping(e, sc, "lower", unicode.ToLower)
}

// compileUpper checks upper(s).
func compileUpper(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	return b.compileCaseMapping(e, sc, "upper", unicode.ToUpper)
}

// compileCaseMapping checks the call e of the function name, which maps each
// character of its STRING argument with to.
func (b *binder) compileCaseMapping(e *syntax.Call, sc *scope, name string, to func(rune) rune) (*Expr, error) {
	xs, err := b.stringArgs(e, sc, name, 1, types.String)
	if err != nil {
		return nil, err
	}
	what, pos := "the function "+name, e.Pos()
	return stringCall(types.String, xs, func(vs []types.Value) (types.Value, error) {
		s, err := mapCase(vs[0].AsString(), to, what, pos)
		if err != nil {
			return types.Value{}, err
		}
		return types.StringValue(s), nil
	}), nil
}

// caseGrowth returns a bound of the bytes of the case mapping of a string of
// n bytes in UTF-8. The mapping of a character of k bytes has at most
// k + k/2 bytes: a character of two bytes can map to one of three.
func caseGrowth(n int) int { return n + n/2 }

// mapCase maps each character of s with to. The result can be longer than
// s, so mapCase checks its size before it builds it, as the value that what
// at the offset pos computes.
func mapCase(s string, to func(rune) rune, what string, pos int) (string, error) {
	if access.BytesSize(caseGrowth(len(s))) > computedMax {
		n := 0
		for _, r := range s {
			n += utf8.RuneLen(to(r))
		}
		if err := checkComputed(access.BytesSize(n), what, pos); err != nil {
			return "", err
		}
	}
	return strings.Map(to, s), nil
}

// compileCharLength checks char_length(s): the number of the characters.
func compileCharLength(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	xs, err := b.stringArgs(e, sc, "char_length", 1, types.String)
	if err != nil {
		return nil, err
	}
	return stringCall(types.Int64, xs, func(vs []types.Value) (types.Value, error) {
		return types.Int64Value(int64(utf8.RuneCountInString(vs[0].AsString()))), nil
	}), nil
}

// compileByteLength checks byte_length(x): the number of the bytes of a
// STRING, in UTF-8, or of a BYTES.
func compileByteLength(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	args, err := arguments(e, 1)
	if err != nil {
		return nil, err
	}
	x, err := b.compileAs(args[0], sc, expect{t: types.Of(types.String)})
	if err != nil {
		return nil, err
	}
	if !isNull(x.typ) && x.typ.Kind() != types.String && x.typ.Kind() != types.Bytes {
		return nil, mismatch(args[0].Pos(), fmt.Sprintf("the function byte_length takes STRING or BYTES as its argument 1, and the argument has the type %s", x.typ))
	}
	return stringCall(types.Int64, []*Expr{x}, func(vs []types.Value) (types.Value, error) {
		if vs[0].Kind() == types.Bytes {
			return types.Int64Value(int64(len(vs[0].AsBytes()))), nil
		}
		return types.Int64Value(int64(len(vs[0].AsString()))), nil
	}), nil
}

// compileTrim checks trim(s [, chars]).
func compileTrim(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	xs, err := b.stringArgs(e, sc, "trim", 1, types.String, types.String)
	if err != nil {
		return nil, err
	}
	return stringCall(types.String, xs, func(vs []types.Value) (types.Value, error) {
		cut := asciiSpace
		if len(vs) == 2 {
			cut = vs[1].AsString()
		}
		return types.StringValue(trimmed(vs[0].AsString(), cut)), nil
	}), nil
}

// shortCut is the most bytes of a cutset that trimmed searches for each
// character. A longer cutset becomes a set, so that the time of trim grows
// with the sum of the lengths of s and of the cutset, and not with their
// product.
const shortCut = 64

// trimmed returns s without the characters of cut at its start and its end.
func trimmed(s, cut string) string {
	if len(cut) <= shortCut {
		return strings.Trim(s, cut)
	}
	set := make(map[rune]struct{})
	for _, r := range cut {
		set[r] = struct{}{}
	}
	return strings.TrimFunc(s, func(r rune) bool {
		_, ok := set[r]
		return ok
	})
}

// compileSubstring checks substring(s, start [, len]). start counts the
// characters from 1.
func compileSubstring(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
	xs, err := b.stringArgs(e, sc, "substring", 2, types.String, types.Int64, types.Int64)
	if err != nil {
		return nil, err
	}
	pos := e.Pos()
	return stringCall(types.String, xs, func(vs []types.Value) (types.Value, error) {
		s, start := vs[0].AsString(), vs[1].AsInt64()
		if start < 1 {
			return types.Value{}, dberr.New(reasons.InvalidValue, fmt.Sprintf("the function substring at the offset %d takes a start of 1 or more", pos))
		}
		length := int64(-1)
		if len(vs) == 3 {
			length = vs[2].AsInt64()
			if length < 0 {
				return types.Value{}, dberr.New(reasons.InvalidValue, fmt.Sprintf("the function substring at the offset %d takes a length of 0 or more", pos))
			}
		}
		return types.StringValue(substringOf(s, start, length)), nil
	}), nil
}

// substringOf returns the characters of s from the character start, counted
// from 1, and at most length of them, or all of them when length is -1.
func substringOf(s string, start, length int64) string {
	i := 0
	for n := int64(1); n < start; n++ {
		if i >= len(s) {
			return ""
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	if length < 0 {
		return s[i:]
	}
	j := i
	for n := int64(0); n < length && j < len(s); n++ {
		_, size := utf8.DecodeRuneInString(s[j:])
		j += size
	}
	return s[i:j]
}
