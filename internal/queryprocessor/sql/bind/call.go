package bind

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// function is a function of SQL that a statement can call.
type function struct {
	// name is the name of the function, in lower case.
	name string
	// compile checks the call e of the function in the scope sc, and
	// returns its expression. It is nil for a function that this server
	// does not run: a call of it fails with UNIMPLEMENTED.
	compile func(b *binder, e *syntax.Call, sc *scope) (*Expr, error)
	// volatile is true for a function that can return another value at
	// each call with the same arguments, such as uuidv7(). The expression
	// of a call of it is Volatile.
	volatile bool
}

// functions holds each function of SQL by its name. Each file of the
// package adds the functions of its area at init, with register. The map
// does not depend on the order of the files.
var functions = map[string]function{}

// register adds the functions fs to functions. It panics when a name is not
// in lower case, or another function has it: such a mistake stops each
// program and each test of the package at its start.
func register(fs ...function) {
	for _, f := range fs {
		if f.name != lowerASCII(f.name) {
			panic("bind: the name of the function " + f.name + " is not in lower case")
		}
		if _, dup := functions[f.name]; dup {
			panic("bind: two functions have the name " + f.name)
		}
		functions[f.name] = f
	}
}

func init() {
	// The aggregate functions, the table functions, and last_insert_value().
	register(
		function{name: "avg"},
		function{name: "count"},
		function{name: "dead_letters"},
		function{name: "last_insert_value"},
		function{name: "max"},
		function{name: "min"},
		function{name: "scheduled_events"},
		function{name: "sum"},
		function{name: "unnest"},
	)
}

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
// have. A function that this server does not run fails with UNIMPLEMENTED.
// Only an aggregate function takes * or DISTINCT, so a call of another
// function with them fails with SQL_SYNTAX.
func (b *binder) compileCall(e *syntax.Call, sc *scope) (*Expr, error) {
	name := lowerASCII(e.Name.Name)
	f, ok := functions[name]
	switch {
	case !ok:
		//msgcheck:allow the name of a function is a name in the text of the statement, which the rule allows
		return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the DB has no function %s", name)), e.Pos())
	case f.compile == nil:
		return nil, notBuilt("this server does not run the function " + name)
	case e.Star || e.Distinct:
		//msgcheck:allow the name is the name of a function of the DB, a constant of the table
		return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the function %s takes no * and no DISTINCT; only an aggregate function takes them", name)), e.Pos())
	}
	x, err := f.compile(b, e, sc)
	if err != nil {
		return nil, err
	}
	if f.volatile {
		x.Volatile = true
		b.volatile++
	}
	return x, nil
}
