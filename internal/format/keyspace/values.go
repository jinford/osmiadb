package keyspace

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/format/keyspace/internal/keyenc"
)

// The list gives the values of a primary key as one part, because the
// columns of the table decide how many values the part has, and of which
// kinds. The functions of this file build and read that part from a list of
// Values, in the encoding that keeps the order of each kind.

// ValueKind is the kind of a Value.
type ValueKind uint8

// The kinds of the values in a key.
const (
	Int64Kind ValueKind = iota + 1
	StringKind
	BoolKind
)

// Value is a value of a column in a key, such as a value of the primary key
// of a row. The zero Value has no kind, and a key cannot hold it.
type Value struct {
	kind ValueKind
	i    int64
	s    string
}

// Int64 returns the Value of the integer v.
func Int64(v int64) Value { return Value{kind: Int64Kind, i: v} }

// String returns the Value of the string s. s can be any bytes.
func String(s string) Value { return Value{kind: StringKind, s: s} }

// Bool returns the Value of the truth value v.
func Bool(v bool) Value {
	if v {
		return Value{kind: BoolKind, i: 1}
	}
	return Value{kind: BoolKind}
}

// Kind returns the kind of v.
func (v Value) Kind() ValueKind { return v.kind }

// AsInt64 returns the integer of a Value of Int64Kind.
func (v Value) AsInt64() int64 { return v.i }

// AsString returns the string of a Value of StringKind.
func (v Value) AsString() string { return v.s }

// AsBool returns the truth value of a Value of BoolKind.
func (v Value) AsBool() bool { return v.i == 1 }

// appendValues appends the encoding of each value of values to key. It fails
// when a value has no kind.
func appendValues(key []byte, values []Value) ([]byte, error) {
	for i, v := range values {
		switch v.kind {
		case Int64Kind:
			key = keyenc.AppendInt64(key, v.i)
		case StringKind:
			key = keyenc.AppendString(key, v.s)
		case BoolKind:
			key = keyenc.AppendBool(key, v.i == 1)
		default:
			return nil, fmt.Errorf("the value %d has no kind", i+1)
		}
	}
	return key, nil
}

// TableRowKey returns the key of the row of the table tableID for tenant,
// whose primary key has the values pk, in the order of the columns of the
// primary key. It fails when a value has no kind, and when the tenant ID has
// the byte that ends a tenant ID in a key.
func TableRowKey(tableID uint64, tenant Tenant, pk []Value) ([]byte, error) {
	key, err := TableRowPrefix(tableID, tenant)
	if err != nil {
		return nil, err
	}
	if key, err = appendValues(key, pk); err != nil {
		return nil, fmt.Errorf("encode a key of the kind table_row: %w", err)
	}
	return key, nil
}

// TableRowValuesSpan returns the range of the keys of the rows of the table
// tableID for tenant whose primary key begins with the values pk, one for
// each of the first len(pk) columns of the primary key. With no value, it is
// the range of every row of the tenant. It fails as TableRowKey does.
func TableRowValuesSpan(tableID uint64, tenant Tenant, pk []Value) (Span, error) {
	key, err := TableRowKey(tableID, tenant, pk)
	if err != nil {
		return Span{}, err
	}
	return prefixSpan(key), nil
}

// DecodeTableRowKey reads a key of a row: the table ID, the tenant ID when
// hasTenant is true, and the values of the primary key, one for each kind of
// kinds. It fails when the key does not have these parts, or has bytes after
// them.
func DecodeTableRowKey(key []byte, hasTenant bool, kinds []ValueKind) (tableID uint64, tenant Tenant, pk []Value, err error) {
	tableID, tenant, rest, err := DecodeTableRowPrefix(key, hasTenant)
	if err != nil {
		return 0, Tenant{}, nil, err
	}
	pk = make([]Value, len(kinds))
	for i, kind := range kinds {
		switch kind {
		case Int64Kind:
			var v int64
			v, rest, err = keyenc.DecodeInt64(rest)
			pk[i] = Int64(v)
		case StringKind:
			var s string
			s, rest, err = keyenc.DecodeString(rest)
			pk[i] = String(s)
		case BoolKind:
			var v bool
			v, rest, err = keyenc.DecodeBool(rest)
			pk[i] = Bool(v)
		default:
			err = fmt.Errorf("the kind %d is no kind of a value", kind)
		}
		if err != nil {
			return 0, Tenant{}, nil, fmt.Errorf("decode a table_row key: the value %d of the primary key: %w", i+1, err)
		}
	}
	if len(rest) != 0 {
		return 0, Tenant{}, nil, fmt.Errorf("decode a table_row key: the key has %d bytes after the primary key", len(rest))
	}
	return tableID, tenant, pk, nil
}
