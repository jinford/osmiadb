package catalog

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"math/bits"
	"slices"
	"unicode/utf8"

	"github.com/osmiadb/osmia/internal/keyspace"
	"github.com/osmiadb/osmia/internal/keyspace/keyenc"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The methods of this file encode and decode the rows of a table. They take
// a definition that EncodeDescriptor accepts, such as one that
// DecodeDescriptor returns.
//
// The key of a row is the tag of table_row, the table ID, and the values of
// the primary key in the encoding of the key version of the table.
//
// The value of a row holds the value of each column that is not in the
// primary key, as a field: the column ID, a header, and the bytes of the
// value. The fields are in the order of the column IDs. The column ID and the
// header are unsigned varints. The header is 0 for NULL, and otherwise 1 more
// than the number of the bytes of the value. The bytes of a value are:
//
//   - INT64: the signed varint of the value.
//   - STRING: the bytes of the UTF-8 string.
//   - BOOL: 00 for false, and 01 for true.
//
// A reader skips the field of a column ID that the table does not have, by
// the header, without its type: the column was dropped, and the table never
// gives its ID again. No column has the ID 0, so a value that begins with the
// byte 00 is free for another encoding of the value of a row.

// RowKey returns the key of the row of t whose primary key has the values
// pk, one for each column of the primary key, in the order of the key. It
// fails when a value does not fit its column.
func (t *Table) RowKey(pk []types.Value) ([]byte, error) {
	if len(pk) != len(t.PrimaryKey.Columns) {
		return nil, fmt.Errorf("encode the key of a row of the table %d: the key has %d values, and the primary key has %d columns", t.ID, len(pk), len(t.PrimaryKey.Columns))
	}
	return t.RowPrefix(pk)
}

// RowPrefix returns the bytes at the start of the keys of the rows of t whose
// primary key begins with the values pk, one for each of the first len(pk)
// columns of the primary key. The keys from RowPrefix(pk) up to
// keyenc.PrefixEnd(RowPrefix(pk)) are those rows. It fails when pk has more
// values than the primary key has columns, or when a value does not fit its
// column.
func (t *Table) RowPrefix(pk []types.Value) ([]byte, error) {
	if len(pk) > len(t.PrimaryKey.Columns) {
		return nil, fmt.Errorf("encode the key of a row of the table %d: the key has %d values, and the primary key has %d columns", t.ID, len(pk), len(t.PrimaryKey.Columns))
	}
	key, err := keyspace.TableRowPrefix(uint64(t.ID), keyspace.NoTenant())
	if err != nil {
		return nil, err
	}
	for i, v := range pk {
		c, err := t.keyColumn(i)
		if err != nil {
			return nil, err
		}
		if err := checkValue(t, c, v); err != nil {
			return nil, fmt.Errorf("encode the key of a row: %w", err)
		}
		switch c.Type.Kind {
		case types.Int64:
			key = keyenc.AppendInt64(key, v.AsInt64())
		case types.String:
			key = keyenc.AppendString(key, v.AsString())
		case types.Bool:
			key = keyenc.AppendBool(key, v.AsBool())
		}
	}
	return key, nil
}

// keyColumn returns the column i of the primary key of t.
func (t *Table) keyColumn(i int) (Column, error) {
	id := t.PrimaryKey.Columns[i]
	pos, found := t.ColumnIndex(id)
	if !found {
		return Column{}, fmt.Errorf("the primary key %q of the table %d has the column ID %d, which is no column of the table", t.PrimaryKey.Name, t.ID, id)
	}
	return t.Columns[pos], nil
}

// DecodeRowKey returns the values of the primary key in the key of a row of
// t, in the order of the key.
func (t *Table) DecodeRowKey(key []byte) ([]types.Value, error) {
	id, _, rest, err := keyspace.DecodeTableRowPrefix(key, false)
	if err != nil {
		return nil, fmt.Errorf("decode the key of a row of the table %d: %w", t.ID, err)
	}
	if ObjectID(id) != t.ID {
		return nil, fmt.Errorf("decode the key of a row of the table %d: the key is of the table %d", t.ID, id)
	}
	pk := make([]types.Value, len(t.PrimaryKey.Columns))
	for i := range pk {
		c, err := t.keyColumn(i)
		if err != nil {
			return nil, err
		}
		switch c.Type.Kind {
		case types.Int64:
			var v int64
			v, rest, err = keyenc.DecodeInt64(rest)
			pk[i] = types.Int64Value(v)
		case types.String:
			var s string
			s, rest, err = keyenc.DecodeString(rest)
			if err == nil && !utf8.ValidString(s) {
				err = fmt.Errorf("the STRING value is not valid UTF-8")
			}
			pk[i] = types.StringValue(s)
		case types.Bool:
			var v bool
			v, rest, err = keyenc.DecodeBool(rest)
			pk[i] = types.BoolValue(v)
		default:
			err = fmt.Errorf("the column has a type that this build does not know")
		}
		if err != nil {
			return nil, fmt.Errorf("decode the key of a row of the table %d: the column %q of the primary key: %w", t.ID, c.Name, err)
		}
	}
	if len(rest) != 0 {
		return nil, fmt.Errorf("decode the key of a row of the table %d: the key has %d bytes after the primary key", t.ID, len(rest))
	}
	return pk, nil
}

// EncodeRow returns the key and the value of the row of t with the values
// row, one for each column of t, in the order of t.Columns. It fails when a
// value does not fit its column.
func (t *Table) EncodeRow(row []types.Value) (key, value []byte, err error) {
	if len(row) != len(t.Columns) {
		return nil, nil, fmt.Errorf("encode a row of the table %d: the row has %d values, and the table has %d columns", t.ID, len(row), len(t.Columns))
	}
	pk := make([]types.Value, len(t.PrimaryKey.Columns))
	for i, id := range t.PrimaryKey.Columns {
		pos, found := t.ColumnIndex(id)
		if !found {
			return nil, nil, fmt.Errorf("encode a row: the primary key %q of the table %d has the column ID %d, which is no column of the table", t.PrimaryKey.Name, t.ID, id)
		}
		pk[i] = row[pos]
	}
	key, err = t.RowKey(pk)
	if err != nil {
		return nil, nil, err
	}
	for _, pos := range t.valueColumns() {
		c := t.Columns[pos]
		if err := checkValue(t, c, row[pos]); err != nil {
			return nil, nil, fmt.Errorf("encode a row: %w", err)
		}
		value = appendField(value, c, row[pos])
	}
	return key, value, nil
}

// valueColumns returns the positions in t.Columns of the columns that are
// not in the primary key, in the order of their IDs.
func (t *Table) valueColumns() []int {
	pos := make([]int, 0, len(t.Columns))
	for i, c := range t.Columns {
		if !t.inPrimaryKey(c.ID) {
			pos = append(pos, i)
		}
	}
	slices.SortFunc(pos, func(a, b int) int { return cmp.Compare(t.Columns[a].ID, t.Columns[b].ID) })
	return pos
}

// checkValue checks that v fits the column c of t: v is NULL and c allows
// NULL, or v has the kind of c. A STRING value must be valid UTF-8.
func checkValue(t *Table, c Column, v types.Value) error {
	switch {
	case v.IsNull():
		if !c.Type.Nullable {
			return fmt.Errorf("the column %q of the table %d does not allow NULL, and the value is NULL", c.Name, t.ID)
		}
	case v.Kind() != c.Type.Kind:
		return fmt.Errorf("the column %q of the table %d has the type %s, and the value is of the kind %s", c.Name, t.ID, c.Type, v.Kind())
	case v.Kind() == types.String && !utf8.ValidString(v.AsString()):
		return fmt.Errorf("the value of the column %q of the table %d is not valid UTF-8", c.Name, t.ID)
	}
	return nil
}

// appendField appends the field of the value v of the column c to dst. v
// fits c.
func appendField(dst []byte, c Column, v types.Value) []byte {
	dst = binary.AppendUvarint(dst, uint64(c.ID))
	if v.IsNull() {
		return append(dst, 0)
	}
	switch c.Type.Kind {
	case types.Int64:
		var buf [binary.MaxVarintLen64]byte
		n := binary.PutVarint(buf[:], v.AsInt64())
		return append(binary.AppendUvarint(dst, uint64(n)+1), buf[:n]...)
	case types.String:
		s := v.AsString()
		return append(binary.AppendUvarint(dst, uint64(len(s))+1), s...)
	case types.Bool:
		if v.AsBool() {
			return append(dst, 2, 1)
		}
		return append(dst, 2, 0)
	}
	return dst
}

// DecodeRow returns the values of the row of t with the key and the value,
// one for each column of t, in the order of t.Columns. It skips the field of
// a column that t does not have. It fails when the value has no field of a
// column of t that is not in the primary key.
func (t *Table) DecodeRow(key, value []byte) ([]types.Value, error) {
	pk, err := t.DecodeRowKey(key)
	if err != nil {
		return nil, err
	}
	row := make([]types.Value, len(t.Columns))
	for i, id := range t.PrimaryKey.Columns {
		pos, _ := t.ColumnIndex(id)
		row[pos] = pk[i]
	}
	seen := make([]bool, len(t.Columns))
	var last uint64
	for rest := value; len(rest) > 0; {
		at := len(value) - len(rest)
		id, n := uvarint(rest)
		switch {
		case n == 0:
			return nil, fmt.Errorf("decode the value of a row of the table %d: the column ID of the field at the position %d is not a varint in its shortest form", t.ID, at)
		case id == 0 || id > uint64(t.MaxColumnID):
			return nil, fmt.Errorf("decode the value of a row of the table %d: the field at the position %d has the column ID %d, which is not from 1 to the highest column ID %d", t.ID, at, id, t.MaxColumnID)
		case id <= last:
			return nil, fmt.Errorf("decode the value of a row of the table %d: the field at the position %d has the column ID %d after the column ID %d", t.ID, at, id, last)
		}
		last = id
		rest = rest[n:]
		header, n := uvarint(rest)
		if n == 0 {
			return nil, fmt.Errorf("decode the value of a row of the table %d: the header of the field of the column ID %d is not a varint in its shortest form", t.ID, id)
		}
		rest = rest[n:]
		var payload []byte
		if header > 0 {
			if header-1 > uint64(len(rest)) {
				return nil, fmt.Errorf("decode the value of a row of the table %d: the field of the column ID %d has %d bytes, and the value has %d bytes after its header", t.ID, id, header-1, len(rest))
			}
			payload, rest = rest[:header-1], rest[header-1:]
		}
		pos, found := t.ColumnIndex(ColumnID(id))
		if !found {
			continue
		}
		c := t.Columns[pos]
		if t.inPrimaryKey(c.ID) {
			return nil, fmt.Errorf("decode the value of a row of the table %d: the value has a field of the column %q of the primary key", t.ID, c.Name)
		}
		v, err := decodeField(c, header == 0, payload)
		if err != nil {
			return nil, fmt.Errorf("decode the value of a row of the table %d: the column %q: %w", t.ID, c.Name, err)
		}
		row[pos] = v
		seen[pos] = true
	}
	for pos, c := range t.Columns {
		if !seen[pos] && !t.inPrimaryKey(c.ID) {
			return nil, fmt.Errorf("decode the value of a row of the table %d: the value has no field of the column %q", t.ID, c.Name)
		}
	}
	return row, nil
}

// decodeField returns the value of the column c in a field: NULL when null
// is true, and otherwise the value whose bytes are payload.
func decodeField(c Column, null bool, payload []byte) (types.Value, error) {
	if null {
		if !c.Type.Nullable {
			return types.Value{}, fmt.Errorf("the value is NULL, and the column does not allow NULL")
		}
		return types.Null(), nil
	}
	switch c.Type.Kind {
	case types.Int64:
		v, n := binary.Varint(payload)
		if n <= 0 || n != len(payload) || n != uvarintLen(uint64(v)<<1^uint64(v>>63)) {
			return types.Value{}, fmt.Errorf("the %d bytes of the INT64 value are not a varint in its shortest form", len(payload))
		}
		return types.Int64Value(v), nil
	case types.String:
		if !utf8.Valid(payload) {
			return types.Value{}, fmt.Errorf("the STRING value is not valid UTF-8")
		}
		return types.StringValue(string(payload)), nil
	case types.Bool:
		if len(payload) != 1 || payload[0] > 1 {
			return types.Value{}, fmt.Errorf("the BOOL value is not the byte 00 or 01")
		}
		return types.BoolValue(payload[0] == 1), nil
	}
	return types.Value{}, fmt.Errorf("the column has a type that this build does not know")
}

// uvarint decodes the unsigned varint at the start of b. n is the number of
// its bytes. n is 0 when b does not begin with a varint in its shortest
// form, so that the encoding of each value is one sequence of bytes.
func uvarint(b []byte) (v uint64, n int) {
	v, n = binary.Uvarint(b)
	if n <= 0 || n != uvarintLen(v) {
		return 0, 0
	}
	return v, n
}

// uvarintLen returns the number of the bytes of the unsigned varint of v.
func uvarintLen(v uint64) int { return (bits.Len64(v|1) + 6) / 7 }
