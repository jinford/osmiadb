package access

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"math/bits"
	"slices"
	"unicode/utf8"

	"github.com/osmiadb/osmia/internal/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The functions of this file encode and decode the rows of a table. They take
// a table whose definition catalog.EncodeDescriptor accepts, such as one that
// catalog.DecodeDescriptor returns.
//
// The key of a row is the tag of table_row, the table ID, the tenant ID when
// the row has a tenant, and the values of the primary key in the encoding of
// the key version of the table. Package keyspace builds and reads it.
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
func (t Table) RowKey(pk []types.Value) ([]byte, error) {
	if len(pk) != len(t.Def.PrimaryKey.Columns) {
		return nil, fmt.Errorf("encode the key of a row of the table %d: the key has %d values, and the primary key has %d columns", t.Def.ID, len(pk), len(t.Def.PrimaryKey.Columns))
	}
	values, err := keyValues(t.Def, pk)
	if err != nil {
		return nil, err
	}
	return keyspace.TableRowKey(uint64(t.Def.ID), t.Tenant, values)
}

// keySpan returns the range of the keys of the rows of t whose primary key
// begins with the values pk, one for each of the first len(pk) columns of
// the primary key. It fails when pk has more values than the primary key
// has columns, or when a value does not fit its column.
func (t Table) keySpan(pk []types.Value) (keyspace.Span, error) {
	values, err := keyValues(t.Def, pk)
	if err != nil {
		return keyspace.Span{}, err
	}
	return keyspace.TableRowValuesSpan(uint64(t.Def.ID), t.Tenant, values)
}

// keyValues returns the values pk of the first len(pk) columns of the
// primary key of t as the values of a key. It fails when pk has more values
// than the primary key has columns, or when a value does not fit its column.
func keyValues(t *catalog.Table, pk []types.Value) ([]keyspace.Value, error) {
	if len(pk) > len(t.PrimaryKey.Columns) {
		return nil, fmt.Errorf("encode the key of a row of the table %d: the key has %d values, and the primary key has %d columns", t.ID, len(pk), len(t.PrimaryKey.Columns))
	}
	values := make([]keyspace.Value, len(pk))
	for i, v := range pk {
		c, err := keyColumn(t, i)
		if err != nil {
			return nil, err
		}
		if err := checkValue(t, c, v); err != nil {
			return nil, fmt.Errorf("encode the key of a row: %w", err)
		}
		switch c.Type.Kind {
		case types.Int64:
			values[i] = keyspace.Int64(v.AsInt64())
		case types.String:
			values[i] = keyspace.String(v.AsString())
		case types.Bool:
			values[i] = keyspace.Bool(v.AsBool())
		}
	}
	return values, nil
}

// keyColumn returns the column i of the primary key of t.
func keyColumn(t *catalog.Table, i int) (catalog.Column, error) {
	id := t.PrimaryKey.Columns[i]
	pos, found := t.ColumnIndex(id)
	if !found {
		return catalog.Column{}, fmt.Errorf("the primary key %q of the table %d has the column ID %d, which is no column of the table", t.PrimaryKey.Name, t.ID, id)
	}
	return t.Columns[pos], nil
}

// keyKinds holds the kind of a value in a key for each kind of a column.
var keyKinds = map[types.Kind]keyspace.ValueKind{
	types.Int64:  keyspace.Int64Kind,
	types.String: keyspace.StringKind,
	types.Bool:   keyspace.BoolKind,
}

// decodeRowKey returns the values of the primary key in the key of a row of
// t, in the order of the key. hasTenant says whether the key has a tenant
// ID.
func decodeRowKey(t *catalog.Table, hasTenant bool, key []byte) ([]types.Value, error) {
	cols := make([]catalog.Column, len(t.PrimaryKey.Columns))
	kinds := make([]keyspace.ValueKind, len(cols))
	for i := range cols {
		c, err := keyColumn(t, i)
		if err != nil {
			return nil, err
		}
		kind, ok := keyKinds[c.Type.Kind]
		if !ok {
			return nil, fmt.Errorf("decode the key of a row of the table %d: the column %q of the primary key has a type that this build does not know", t.ID, c.Name)
		}
		cols[i], kinds[i] = c, kind
	}
	id, _, values, err := keyspace.DecodeTableRowKey(key, hasTenant, kinds)
	if err != nil {
		return nil, fmt.Errorf("decode the key of a row of the table %d: %w", t.ID, err)
	}
	if catalog.ObjectID(id) != t.ID {
		return nil, fmt.Errorf("decode the key of a row of the table %d: the key is of the table %d", t.ID, id)
	}
	pk := make([]types.Value, len(values))
	for i, v := range values {
		switch v.Kind() {
		case keyspace.Int64Kind:
			pk[i] = types.Int64Value(v.AsInt64())
		case keyspace.StringKind:
			if !utf8.ValidString(v.AsString()) {
				return nil, fmt.Errorf("decode the key of a row of the table %d: the column %q of the primary key: the STRING value is not valid UTF-8", t.ID, cols[i].Name)
			}
			pk[i] = types.StringValue(v.AsString())
		case keyspace.BoolKind:
			pk[i] = types.BoolValue(v.AsBool())
		}
	}
	return pk, nil
}

// EncodeRow returns the key and the value of the row of t with the values
// row, one for each column of t, in the order of its columns. It fails when
// a value does not fit its column. It checks no limit of the size of a row:
// Encode does.
func (tbl Table) EncodeRow(row []types.Value) (key, value []byte, err error) {
	t := tbl.Def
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
	key, err = tbl.RowKey(pk)
	if err != nil {
		return nil, nil, err
	}
	for _, pos := range valueColumns(t) {
		c := t.Columns[pos]
		if err := checkValue(t, c, row[pos]); err != nil {
			return nil, nil, fmt.Errorf("encode a row: %w", err)
		}
		value = appendField(value, c, row[pos])
	}
	return key, value, nil
}

// inPrimaryKey reports whether the column id is a column of the primary key
// of t.
func inPrimaryKey(t *catalog.Table, id catalog.ColumnID) bool {
	return slices.Contains(t.PrimaryKey.Columns, id)
}

// valueColumns returns the positions in t.Columns of the columns that are
// not in the primary key, in the order of their IDs.
func valueColumns(t *catalog.Table) []int {
	pos := make([]int, 0, len(t.Columns))
	for i, c := range t.Columns {
		if !inPrimaryKey(t, c.ID) {
			pos = append(pos, i)
		}
	}
	slices.SortFunc(pos, func(a, b int) int { return cmp.Compare(t.Columns[a].ID, t.Columns[b].ID) })
	return pos
}

// checkValue checks that v fits the column c of t: v is NULL and c allows
// NULL, or v has the kind of c. A STRING value must be valid UTF-8.
func checkValue(t *catalog.Table, c catalog.Column, v types.Value) error {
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

// ValuesSize returns the size of the values of a row of a result: for each
// value, the bytes of the field that the value of a row of a table stores
// for it, without the ID of the column. A row of a result has no column of
// a table, so its values have no ID.
func ValuesSize(values []types.Value) int {
	n := 0
	for _, v := range values {
		n += fieldValueSize(v)
	}
	return n
}

// fieldValueSize returns the bytes that appendField appends for the value
// v after the ID of the column.
func fieldValueSize(v types.Value) int {
	var payload int
	switch v.Kind() {
	case types.Int64:
		var buf [binary.MaxVarintLen64]byte
		payload = binary.PutVarint(buf[:], v.AsInt64())
	case types.String:
		payload = len(v.AsString())
	case types.Bool:
		payload = 1
	default:
		return 1
	}
	var buf [binary.MaxVarintLen64]byte
	return binary.PutUvarint(buf[:], uint64(payload)+1) + payload
}

// appendField appends the field of the value v of the column c to dst. v
// fits c.
func appendField(dst []byte, c catalog.Column, v types.Value) []byte {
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
// one for each column of t, in the order of its columns. It skips the field
// of a column that t does not have. It fails when the value has no field of
// a column of t that is not in the primary key.
func (tbl Table) DecodeRow(key, value []byte) ([]types.Value, error) {
	t := tbl.Def
	_, hasTenant := tbl.Tenant.ID()
	pk, err := decodeRowKey(t, hasTenant, key)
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
		pos, found := t.ColumnIndex(catalog.ColumnID(id))
		if !found {
			continue
		}
		c := t.Columns[pos]
		if inPrimaryKey(t, c.ID) {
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
		if !seen[pos] && !inPrimaryKey(t, c.ID) {
			return nil, fmt.Errorf("decode the value of a row of the table %d: the value has no field of the column %q", t.ID, c.Name)
		}
	}
	return row, nil
}

// decodeField returns the value of the column c in a field: NULL when null
// is true, and otherwise the value whose bytes are payload.
func decodeField(c catalog.Column, null bool, payload []byte) (types.Value, error) {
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
