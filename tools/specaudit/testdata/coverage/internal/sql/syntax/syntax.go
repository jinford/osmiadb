// Package syntax stands in for the SQL parser.
package syntax

// StatementKind is the kind of a statement.
type StatementKind uint8

// The kinds of statements.
const (
	KindSelect StatementKind = iota + 1
	KindInsert
	KindDelete
	KindDeleteDeadLetters
	KindDropTable
)

type kindInfo struct{ name string }

var kinds = [...]kindInfo{
	KindSelect:            {"SELECT"},
	KindInsert:            {"INSERT"},
	KindDelete:            {"DELETE"},
	KindDeleteDeadLetters: {"DELETE FROM dead_letters()"},
	KindDropTable:         {"DROP TABLE"},
}

// String returns the name of the kind.
func (k StatementKind) String() string { return kinds[k].name }

// Query is SELECT.
type Query struct{}

// Kind returns KindSelect.
func (*Query) Kind() StatementKind { return KindSelect }

// Delete is DELETE, or a delete from dead_letters().
type Delete struct{ DeadLetters bool }

// Kind returns KindDelete or KindDeleteDeadLetters.
func (n *Delete) Kind() StatementKind {
	if n.DeadLetters {
		return KindDeleteDeadLetters
	}
	return KindDelete
}

// TypeKind is the kind of a type.
type TypeKind uint8

// The kinds of types.
const (
	TypeBool TypeKind = iota + 1
	TypeInt64
	TypeDecimal
	TypeArray
)

var typeNames = map[string]TypeKind{
	"BOOL":    TypeBool,
	"INT64":   TypeInt64,
	"DECIMAL": TypeDecimal,
	"ARRAY":   TypeArray,
}

// Lookup returns the kind of a type.
func Lookup(name string) TypeKind { return typeNames[name] }

// BinaryOp is an operator with two operands.
type BinaryOp uint8

// The operators with two operands.
const (
	OpAdd BinaryOp = iota + 1
	OpSub
	OpEq
	OpDistinct
	OpNotDistinct
)

// In is X [NOT] IN (...).
type In struct{}

// Like is X [NOT] LIKE Pattern.
type Like struct{}

// Uses uses its own identifiers, which does not put them in the
// implementation.
func Uses() any { return []any{OpSub, TypeInt64, &Like{}, KindInsert} }
