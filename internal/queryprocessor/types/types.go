// Package types holds the types of SQL and their values.
package types

import "fmt"

// Kind is a type without Nullable. The zero Kind is no type.
type Kind uint8

// The kinds.
const (
	Int64 Kind = iota + 1
	String
	Bool
)

// String returns the name of the kind in SQL, such as "INT64".
func (k Kind) String() string {
	switch k {
	case Int64:
		return "INT64"
	case String:
		return "STRING"
	case Bool:
		return "BOOL"
	}
	return fmt.Sprintf("Kind(%d)", uint8(k))
}

// Valid reports whether k is one of the kinds.
func (k Kind) Valid() bool {
	switch k {
	case Int64, String, Bool:
		return true
	}
	return false
}

// Type is the type of a column: a kind, and whether the column allows NULL.
type Type struct {
	Kind Kind
	// Nullable is true when the type allows NULL: the type is
	// Nullable(Kind).
	Nullable bool
}

// String returns the name of the type in SQL, such as "INT64" or
// "Nullable(STRING)".
func (t Type) String() string {
	if t.Nullable {
		return "Nullable(" + t.Kind.String() + ")"
	}
	return t.Kind.String()
}

// Value is one value of SQL. The zero Value is NULL. Two Values are equal
// with == when they have the same kind and the same value.
//
// Value has no String method, so that a value of the data does not reach the
// text of an error or a log line through fmt.
type Value struct {
	kind Kind
	i    int64
	s    string
}

// Null returns NULL.
func Null() Value { return Value{} }

// Int64Value returns the INT64 value v.
func Int64Value(v int64) Value { return Value{kind: Int64, i: v} }

// StringValue returns the STRING value s. A STRING value is valid UTF-8, and
// StringValue does not check it. The encodings of the keys and the rows
// refuse a value that is not valid UTF-8.
func StringValue(s string) Value { return Value{kind: String, s: s} }

// BoolValue returns the BOOL value v.
func BoolValue(v bool) Value {
	if v {
		return Value{kind: Bool, i: 1}
	}
	return Value{kind: Bool}
}

// IsNull reports whether v is NULL.
func (v Value) IsNull() bool { return v.kind == 0 }

// Kind returns the kind of v. It is the zero Kind for NULL.
func (v Value) Kind() Kind { return v.kind }

// AsInt64 returns the integer of v. It panics when v is not an INT64 value.
func (v Value) AsInt64() int64 {
	v.must(Int64)
	return v.i
}

// AsString returns the string of v. It panics when v is not a STRING value.
func (v Value) AsString() string {
	v.must(String)
	return v.s
}

// AsBool returns the truth value of v. It panics when v is not a BOOL value.
func (v Value) AsBool() bool {
	v.must(Bool)
	return v.i != 0
}

// must panics when v does not have the kind k.
func (v Value) must(k Kind) {
	if v.kind != k {
		panic(fmt.Sprintf("types: a value of the kind %s is used as a value of the kind %s", v.kindName(), k))
	}
}

// kindName returns the name of the kind of v, or "NULL".
func (v Value) kindName() string {
	if v.IsNull() {
		return "NULL"
	}
	return v.kind.String()
}
