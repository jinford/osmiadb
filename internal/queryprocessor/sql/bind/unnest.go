package bind

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// Unnest is the source of the item unnest(arr) of FROM: one row for each
// element of the Array, in the order of the elements. The row has one
// column, the element.
type Unnest struct {
	// Array is the argument. It can read the columns of the items of FROM
	// before the item, and of the levels that enclose the query.
	Array *Expr
}

func (*Unnest) source() {}

// tableFunction binds the item f of FROM, a call of a function that returns
// rows: it adds the relation of the rows to the scope sc, and returns the
// source of the rows. A name that no function in FROM has fails with
// SQL_SYNTAX, as for a function in an expression.
//
// unnest(arr) takes an Array, and its column has the type of the elements.
// The column and the item have the name that AS gives, or else the name
// unnest. The argument reads the items of FROM before the item, so that a
// query can join each row to the elements of its Array column: FROM t CROSS
// JOIN unnest(t.tags) AS tag.
func (b *binder) tableFunction(f *syntax.TableFunc, sc *scope) (Source, error) {
	name := lowerASCII(f.Name.Name)
	switch name {
	case "unnest":
	case "dead_letters", "scheduled_events":
		return nil, notBuilt("this server does not run the function " + name)
	default:
		//msgcheck:allow the name of a function is a name in the text of the statement, which the rule allows
		return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the DB has no function %s in FROM", name)), f.Pos())
	}
	if len(f.Args) != 1 {
		//msgcheck:allow the number is a count
		return nil, at(dberr.New(reasons.SqlSyntax, fmt.Sprintf("the call of the function unnest has %d arguments, and the function takes 1", len(f.Args))), f.Pos())
	}
	arg := f.Args[0]
	x, err := b.compile(arg, sc)
	if err != nil {
		return nil, err
	}
	switch {
	case x.typ.Kind() != types.Array:
		return nil, mismatch(arg.Pos(), fmt.Sprintf("unnest takes an Array, and the argument has the type %s", typeName(x.typ)))
	case !x.typ.Complete():
		return nil, mismatch(arg.Pos(), "the Array of unnest does not give the type of its elements; write CAST(<array> AS Array(<type>))")
	}
	r := &relation{name: "unnest", columns: []Column{{Name: "unnest", Type: x.typ.Elem()}}}
	if f.Alias != nil {
		r.name, r.columns[0].Name = f.Alias.Name, f.Alias.Name
	}
	r.qualifiers = []qualifier{{name: r.name}}
	if err := sc.add(r, f.Pos()); err != nil {
		return nil, err
	}
	return &Unnest{Array: x}, nil
}

// typeName returns the name of the type t in a message: NULL for the type
// of NULL alone, which has no type.
func typeName(t types.Type) string {
	if isNull(t) {
		return "NULL"
	}
	return t.String()
}
