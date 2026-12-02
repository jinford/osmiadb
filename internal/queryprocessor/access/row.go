package access

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"math/bits"
	"slices"
	"unicode/utf8"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// The functions of this file encode and decode the rows of a table. They take
// a table whose definition catalog.EncodeDescriptor accepts, such as one that
// catalog.DecodeDescriptor returns.
//
// The key of a row is the tag of table_row, the table ID, the tenant ID of
// the row when the table has a tenant column, and the values of the primary
// key in the encoding of the key version of the table. Package keyspace
// builds and reads it. The tenant ID of a row is the tenant ID of the value
// of its tenant column, which package tenant converts.
//
// The value of a row holds the value of each column whose value the key does
// not hold: each column that is not in the primary key, and is not the
// tenant column. The key holds the value of the tenant column as the tenant
// ID, and the decoding converts it back. The value holds each such column as
// a field: the column ID, a header, and the bytes of the value. The fields
// are in the order of the column IDs. The column ID and the header are
// unsigned varints. The header is 0 for NULL, and otherwise 1 more than the
// number of the bytes of the value. The bytes of a value are:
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
// pk, one for each column of the primary key, in the order of the key. In a
// table with a tenant column, the row is of the tenant of the transaction.
// It fails when a value does not fit its column, and when t has a tenant
// column and the transaction has no tenant ID.
func (t Table) RowKey(pk []types.Value) ([]byte, error) {
	kt, err := keyTenant(t.Def, t.Tenant)
	if err != nil {
		return nil, err
	}
	return rowKey(t.Def, kt, pk)
}

// rowKey returns the key of the row of t with the tenant part kt, from
// keyTenant, whose primary key has the values pk.
func rowKey(t *catalog.Table, kt keyspace.Tenant, pk []types.Value) ([]byte, error) {
	if len(pk) != len(t.PrimaryKey.Columns) {
		return nil, fmt.Errorf("encode the key of a row of the table %d: the key has %d values, and the primary key has %d columns", t.ID, len(pk), len(t.PrimaryKey.Columns))
	}
	values, err := keyValues(t, pk)
	if err != nil {
		return nil, err
	}
	return keyspace.TableRowKey(uint64(t.ID), kt, values)
}

// keyTenant returns the tenant part of the keys of the rows of t of the
// tenant id: no tenant ID when t has no tenant column, and id otherwise. It
// is the one place that gives the tenant part of a key, so the part agrees
// with the definition. It fails when t has a tenant column and id is the
// zero ID.
func keyTenant(t *catalog.Table, id tenant.ID) (keyspace.Tenant, error) {
	if !t.HasTenant() {
		return keyspace.NoTenant(), nil
	}
	s, ok := id.Get()
	if !ok {
		return keyspace.Tenant{}, fmt.Errorf("encode the key of a row of the table %d: the table has a tenant column, and the row has no tenant ID", t.ID)
	}
	return keyspace.ForTenant(s), nil
}

// rowTenant returns the tenant ID of the row row of t, which has a value for
// each column of t: the tenant ID of the value of its tenant column, or the
// zero ID when t has no tenant column. It fails with INVALID_VALUE when the
// value breaks the rule of tenant IDs, and fails when the value does not fit
// the column. name is the name of the table, for the error.
func rowTenant(t *catalog.Table, name string, row []types.Value) (tenant.ID, error) {
	if !t.HasTenant() {
		return tenant.ID{}, nil
	}
	pos, found := t.ColumnIndex(t.TenantColumn)
	if !found {
		return tenant.ID{}, fmt.Errorf("the table %d has the tenant column ID %d, which is no column of the table", t.ID, t.TenantColumn)
	}
	c := t.Columns[pos]
	if err := checkValue(t, c, row[pos]); err != nil {
		return tenant.ID{}, fmt.Errorf("encode a row: %w", err)
	}
	return tenant.Of(row[pos], "the tenant column "+c.Name+" of a row of the table "+name)
}

// tenantSpans returns the spans of the keys of the rows of the tenant id in
// the table t, which has a tenant column, with the index entries and the
// unique entries of those rows. A table has no index and no unique
// constraint but its primary key, so the rows of one tenant are one span.
// It fails when t has no tenant column, or id is the zero ID.
func tenantSpans(t *catalog.Table, id tenant.ID) ([]keyspace.Span, error) {
	if !t.HasTenant() {
		return nil, fmt.Errorf("the spans of a tenant of the table %d: the table has no tenant column", t.ID)
	}
	kt, err := keyTenant(t, id)
	if err != nil {
		return nil, err
	}
	rows, err := keyspace.TableRowSpan(uint64(t.ID), kt.Scope())
	if err != nil {
		return nil, err
	}
	return []keyspace.Span{rows}, nil
}

// keySpan returns the range of the keys of the rows of t whose primary key
// begins with the values pk, one for each of the first len(pk) columns of
// the primary key. In a table with a tenant column, the rows are of the
// tenant of the transaction. It fails when pk has more values than the
// primary key has columns, when a value does not fit its column, and when t
// has a tenant column and the transaction has no tenant ID.
func (t Table) keySpan(pk []types.Value) (keyspace.Span, error) {
	kt, err := keyTenant(t.Def, t.Tenant)
	if err != nil {
		return keyspace.Span{}, err
	}
	values, err := keyValues(t.Def, pk)
	if err != nil {
		return keyspace.Span{}, err
	}
	return keyspace.TableRowValuesSpan(uint64(t.Def.ID), kt, values)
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

// decodeKey returns the values that the key of a row of t holds, one for each
// column of t in the order of its columns: the values of the primary key and
// of the tenant column, and NULL for each other column.
func decodeKey(t *catalog.Table, key []byte) ([]types.Value, error) {
	kt, pk, err := decodeRowKey(t, key)
	if err != nil {
		return nil, err
	}
	row := make([]types.Value, len(t.Columns))
	for i, id := range t.PrimaryKey.Columns {
		pos, _ := t.ColumnIndex(id)
		row[pos] = pk[i]
	}
	if !t.HasTenant() {
		return row, nil
	}
	pos, found := t.ColumnIndex(t.TenantColumn)
	if !found {
		return nil, fmt.Errorf("decode the key of a row of the table %d: the tenant column ID %d is no column of the table", t.ID, t.TenantColumn)
	}
	c := t.Columns[pos]
	s, _ := kt.ID()
	id, err := tenant.Parse(s, "the tenant ID of the key")
	if err != nil {
		return nil, fmt.Errorf("decode the key of a row of the table %d: the tenant ID breaks the rule of tenant IDs", t.ID)
	}
	v, ok := id.Value(c.Type.Kind)
	switch {
	case !ok:
		return nil, fmt.Errorf("decode the key of a row of the table %d: the tenant ID is no value of the tenant column %q of the type %s", t.ID, c.Name, c.Type)
	case inPrimaryKey(t, c.ID) && row[pos] != v:
		return nil, fmt.Errorf("decode the key of a row of the table %d: the tenant ID is not the value of the tenant column %q in the primary key", t.ID, c.Name)
	}
	row[pos] = v
	return row, nil
}

// decodeRowKey returns the tenant part and the values of the primary key in
// the key of a row of t, in the order of the key. The key has a tenant ID
// when t has a tenant column.
func decodeRowKey(t *catalog.Table, key []byte) (keyspace.Tenant, []types.Value, error) {
	cols := make([]catalog.Column, len(t.PrimaryKey.Columns))
	kinds := make([]keyspace.ValueKind, len(cols))
	for i := range cols {
		c, err := keyColumn(t, i)
		if err != nil {
			return keyspace.Tenant{}, nil, err
		}
		kind, ok := keyKinds[c.Type.Kind]
		if !ok {
			return keyspace.Tenant{}, nil, fmt.Errorf("decode the key of a row of the table %d: the column %q of the primary key has a type that this build does not know", t.ID, c.Name)
		}
		cols[i], kinds[i] = c, kind
	}
	id, kt, values, err := keyspace.DecodeTableRowKey(key, t.HasTenant(), kinds)
	if err != nil {
		return keyspace.Tenant{}, nil, fmt.Errorf("decode the key of a row of the table %d: %w", t.ID, err)
	}
	if catalog.ObjectID(id) != t.ID {
		return keyspace.Tenant{}, nil, fmt.Errorf("decode the key of a row of the table %d: the key is of the table %d", t.ID, id)
	}
	pk := make([]types.Value, len(values))
	for i, v := range values {
		switch v.Kind() {
		case keyspace.Int64Kind:
			pk[i] = types.Int64Value(v.AsInt64())
		case keyspace.StringKind:
			if !utf8.ValidString(v.AsString()) {
				return keyspace.Tenant{}, nil, fmt.Errorf("decode the key of a row of the table %d: the column %q of the primary key: the STRING value is not valid UTF-8", t.ID, cols[i].Name)
			}
			pk[i] = types.StringValue(v.AsString())
		case keyspace.BoolKind:
			pk[i] = types.BoolValue(v.AsBool())
		}
	}
	return kt, pk, nil
}

// EncodeRow returns the key and the value of the row of t with the values
// row, one for each column of t, in the order of its columns. The key has the
// tenant ID of the row, whatever the tenant of the transaction is. It fails
// when a value does not fit its column, or the value of the tenant column
// breaks the rule of tenant IDs. It checks no limit of the size of a row,
// and does not compare the tenant of the row with the tenant of the
// transaction: Encode does.
func (tbl Table) EncodeRow(row []types.Value) (key, value []byte, err error) {
	t := tbl.Def
	if len(row) != len(t.Columns) {
		return nil, nil, fmt.Errorf("encode a row of the table %d: the row has %d values, and the table has %d columns", t.ID, len(row), len(t.Columns))
	}
	id, err := rowTenant(t, tbl.Name, row)
	if err != nil {
		return nil, nil, err
	}
	return encodeRow(t, id, row)
}

// encodeRow returns the key and the value of the row row of t, whose tenant
// ID is id, from rowTenant.
func encodeRow(t *catalog.Table, id tenant.ID, row []types.Value) (key, value []byte, err error) {
	pk, err := primaryKeyOf(t, row)
	if err != nil {
		return nil, nil, err
	}
	kt, err := keyTenant(t, id)
	if err != nil {
		return nil, nil, err
	}
	key, err = rowKey(t, kt, pk)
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

// inKey reports whether the key of a row of t holds the value of the column
// id: the column is in the primary key, or is the tenant column.
func inKey(t *catalog.Table, id catalog.ColumnID) bool {
	return inPrimaryKey(t, id) || id == t.TenantColumn
}

// valueColumns returns the positions in t.Columns of the columns whose value
// the key of a row does not hold, in the order of their IDs.
func valueColumns(t *catalog.Table) []int {
	pos := make([]int, 0, len(t.Columns))
	for i, c := range t.Columns {
		if !inKey(t, c.ID) {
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
// one for each column of t, in the order of its columns. It reads the rows
// of every tenant, whatever the tenant of the transaction is. It skips the
// field of a column that t does not have. It fails when the value has no
// field of a column of t whose value the key does not hold.
func (tbl Table) DecodeRow(key, value []byte) ([]types.Value, error) {
	t := tbl.Def
	row, err := decodeKey(t, key)
	if err != nil {
		return nil, err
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
		if inKey(t, c.ID) {
			return nil, fmt.Errorf("decode the value of a row of the table %d: the value has a field of the column %q, whose value the key holds", t.ID, c.Name)
		}
		v, err := decodeField(c, header == 0, payload)
		if err != nil {
			return nil, fmt.Errorf("decode the value of a row of the table %d: the column %q: %w", t.ID, c.Name, err)
		}
		row[pos] = v
		seen[pos] = true
	}
	for pos, c := range t.Columns {
		if !seen[pos] && !inKey(t, c.ID) {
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
