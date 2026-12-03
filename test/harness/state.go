package harness

import (
	"bytes"
	"fmt"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"maps"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// CheckState checks TX-5 on the committed state m: the rules of the primary
// key, of NULL, and of the links. The harness reads m from the data
// directory of a server.
//
//   - Each descriptor of a table decodes, and each name of a table in the
//     namespace public names the descriptor of a table.
//   - Each row is a row of a table that has a descriptor. Its key is the
//     encoding of a primary key of the table, and its value has a field for
//     each other column of the table.
//   - A column that does not allow NULL holds no NULL. A Struct with NULL in
//     a field that does not allow NULL does not decode.
//   - Each value of a link, a REF column, that is not NULL names a row of
//     the target of the link, in the tenant of its own row.
//
// The decode of a key takes only the bytes that the encoding of its values
// writes, and a key holds no NULL. So no two keys of rows hold one primary
// key, and no primary key holds NULL.
func CheckState(m Model) []Violation {
	_, vs := decodeState(m)
	return append(vs, linkViolations(m)...)
}

// linkViolations returns the violations of TX-5 of the links of the state
// m: a value of a link that names no row of its target. A row or a
// definition that does not decode is a violation that decodeState reports.
func linkViolations(m Model) []Violation {
	tables := map[catalog.ObjectID]*catalog.Table{}
	for key, value := range m.Tables {
		if !bytes.HasPrefix([]byte(key), keys.Descriptor.Tag()) {
			continue
		}
		id, err := catalog.DecodeDescriptorKey([]byte(key))
		if err != nil {
			continue
		}
		if d, err := catalog.DecodeDescriptor(id, []byte(value)); err == nil {
			if t, ok := d.(*catalog.Table); ok {
				tables[id] = t
			}
		}
	}
	var vs []Violation
	for _, key := range slices.Sorted(maps.Keys(m.Tables)) {
		if !bytes.HasPrefix([]byte(key), keys.TableRow.Tag()) {
			continue
		}
		id, err := rowTable([]byte(key))
		t := tables[id]
		if err != nil || t == nil || !slices.ContainsFunc(t.Columns, catalog.Column.IsLink) {
			continue
		}
		row, err := access.Table{Def: nullable(t)}.DecodeRow([]byte(key), []byte(m.Tables[key]))
		if err != nil {
			continue
		}
		ten := tenant.ID{}
		if pos, ok := t.ColumnIndex(t.TenantColumn); ok && t.HasTenant() {
			if ten, err = tenant.Of(row[pos], "the tenant column"); err != nil {
				continue
			}
		}
		for i, c := range t.Columns {
			if !c.IsLink() || row[i].IsNull() {
				continue
			}
			target := tables[catalog.ObjectID(c.Type.Target().ID)]
			if target == nil {
				vs = append(vs, stateViolation("the column %s of the row %x of the table %d names a row of the table %d, which has no descriptor", c.Name, key, t.ID, c.Type.Target().ID))
				continue
			}
			of := ten
			if !target.HasTenant() {
				of = tenant.ID{}
			}
			named, err := access.Table{Def: target, Tenant: of}.RowKey([]types.Value{row[i]})
			if err != nil {
				vs = append(vs, stateViolation("the column %s of the row %x of the table %d holds no key of the table %d: %v", c.Name, key, t.ID, target.ID, err))
				continue
			}
			if _, found := m.Tables[string(named)]; !found {
				vs = append(vs, stateViolation("the column %s of the row %x of the table %d names the row %x of the table %d, which does not exist", c.Name, key, t.ID, named, target.ID))
			}
		}
	}
	return vs
}

// stateViolation returns a violation of TX-5 that the check of the state
// found.
func stateViolation(format string, args ...any) Violation {
	return Violation{Check: CheckNameState, Invariant: "TX-5", Message: fmt.Sprintf(format, args...)}
}

// decodedState is the content of the Table / State layer, with the tables of
// the namespace public decoded.
type decodedState struct {
	// tables holds each table of the namespace public by its name.
	tables map[string]decodedTable
	// other holds each key that is not a descriptor, a name, or a row of
	// such a table, and not the id_counter, with its value.
	other map[string]string
}

// decodedTable is a table of the namespace public: the value of its
// descriptor, which does not hold the object ID of the table, and the
// rowSet of its rows.
type decodedTable struct {
	descriptor string
	rows       []string
}

// decodeState decodes the content of the Table / State layer m. It returns
// the violations of TX-5 that it finds on the way.
func decodeState(m Model) (decodedState, []Violation) {
	s := decodedState{tables: map[string]decodedTable{}, other: map[string]string{}}
	var vs []Violation
	tables := map[catalog.ObjectID]*catalog.Table{}
	names := map[catalog.ObjectID]string{}
	rowKeys := map[catalog.ObjectID][]string{}
	for _, key := range slices.Sorted(maps.Keys(m.Tables)) {
		k, value := []byte(key), m.Tables[key]
		switch {
		case bytes.HasPrefix(k, keys.Descriptor.Tag()):
			id, err := catalog.DecodeDescriptorKey(k)
			if err != nil {
				vs = append(vs, stateViolation("the descriptor key %x does not decode: %v", k, err))
				continue
			}
			d, err := catalog.DecodeDescriptor(id, []byte(value))
			if err != nil {
				vs = append(vs, stateViolation("the descriptor of the object %d does not decode: %v", id, err))
				continue
			}
			if t, ok := d.(*catalog.Table); ok {
				tables[id] = t
				continue
			}
		case bytes.HasPrefix(k, keys.Name.Tag()):
			ns, name, err := catalog.DecodeNameKey(k)
			if err != nil {
				vs = append(vs, stateViolation("the name key %x does not decode: %v", k, err))
				continue
			}
			target, err := catalog.DecodeNameTarget([]byte(value))
			if err != nil {
				vs = append(vs, stateViolation("the name %s does not decode: %v", name, err))
				continue
			}
			if ns == catalog.PublicID && target.Kind == catalog.KindTable {
				names[target.ID] = name
				continue
			}
		case bytes.HasPrefix(k, keys.IdCounter.Tag()):
			continue
		case bytes.HasPrefix(k, keys.TableRow.Tag()):
			id, err := rowTable(k)
			if err != nil {
				vs = append(vs, stateViolation("the key %x of a row does not decode: %v", k, err))
				continue
			}
			rowKeys[id] = append(rowKeys[id], key)
			continue
		}
		s.other[key] = value
	}
	for _, id := range slices.Sorted(maps.Keys(names)) {
		if tables[id] == nil {
			vs = append(vs, stateViolation("the name %s names the table %d, which has no descriptor", names[id], id))
			continue
		}
		s.tables[names[id]] = decodedTable{descriptor: m.Tables[string(catalog.DescriptorKey(id))]}
	}
	for _, id := range slices.Sorted(maps.Keys(rowKeys)) {
		t, ks := tables[id], rowKeys[id]
		if t == nil {
			vs = append(vs, stateViolation("the state has rows of the table %d, which has no descriptor: %d rows", id, len(ks)))
			continue
		}
		name, named := names[id]
		if !named {
			name = fmt.Sprintf("%d", id)
		}
		var rows [][]Value
		for _, key := range ks {
			r, problem := checkRow(t, []byte(key), []byte(m.Tables[key]))
			if problem != "" {
				vs = append(vs, stateViolation("the row %x of the table %s %s", key, name, problem))
			}
			if r.values != nil {
				rows = append(rows, r.values)
			}
		}
		if !named {
			continue
		}
		dt := s.tables[name]
		dt.rows = rowSet(rows)
		s.tables[name] = dt
	}
	return s, vs
}

// checkRow decodes the row of t with the key and the value, and says which
// rule of CheckState the row breaks, as the end of a sentence about the row.
// It returns "" for a row that breaks no rule, and a row without values for
// a row that does not decode.
func checkRow(t *catalog.Table, key, value []byte) (storedRow, string) {
	r, err := decodeRow(t, key, value)
	if err != nil {
		return storedRow{}, fmt.Sprintf("does not decode: %v", err)
	}
	var cols []string
	for i, c := range t.Columns {
		if r.values[i].isNull() && !c.Type.Nullable() {
			cols = append(cols, c.Name)
		}
	}
	if len(cols) > 0 {
		return r, fmt.Sprintf("has NULL in the columns %s, which do not allow NULL", strings.Join(cols, ", "))
	}
	return r, ""
}

// decodeRow decodes the row of t with the key and the value. The row keeps a
// NULL in a column that does not allow NULL, which CheckState reports.
func decodeRow(t *catalog.Table, key, value []byte) (storedRow, error) {
	typed, err := access.Table{Def: nullable(t)}.DecodeRow(key, value)
	if err != nil {
		return storedRow{}, err
	}
	row := make([]Value, len(typed))
	for i, v := range typed {
		if row[i], err = valueOf(v, t.Columns[i].Type); err != nil {
			return storedRow{}, fmt.Errorf("the column %s: %w", t.Columns[i].Name, err)
		}
	}
	text, err := rowKey(t, row)
	if err != nil {
		return storedRow{}, err
	}
	return storedRow{key: text, values: row}, nil
}

// keyText returns the text of the key of the row of t whose key is key, as
// rowKey returns it.
func keyText(t *catalog.Table, key []byte) (string, error) {
	// The row of a table that has only the columns of the key has no value.
	k := *t
	k.Columns = nil
	for _, c := range t.Columns {
		if t.HasTenant() && c.ID == t.TenantColumn || slices.Contains(t.PrimaryKey.Columns, c.ID) {
			k.Columns = append(k.Columns, c)
		}
	}
	r, err := decodeRow(&k, key, nil)
	if err != nil {
		return "", err
	}
	return r.key, nil
}

// nullable returns a copy of t in which each column that can allow NULL
// allows NULL, so that a row with NULL in a column that does not allow NULL
// decodes. An Array and a Map cannot allow NULL.
func nullable(t *catalog.Table) *catalog.Table {
	c := *t
	c.Columns = slices.Clone(t.Columns)
	for i := range c.Columns {
		if n, err := types.NullableOf(c.Columns[i].Type); err == nil {
			c.Columns[i].Type = n
		}
	}
	return &c
}

// entryRowViolations returns the violations of TX-5 of the rows that the
// entry at lsn with the changes ch writes.
func entryRowViolations(lsn logentry.LSN, ch *entryChanges) []Violation {
	var vs []Violation
	for _, key := range slices.Sorted(maps.Keys(ch.puts)) {
		t := ch.rowTables[key]
		if _, problem := checkRow(t, []byte(key), ch.puts[key]); problem != "" {
			vs = append(vs, stateViolation("the committed entry at LSN %d writes the row %x of the table %d, which %s", lsn, key, t.ID, problem))
		}
	}
	return vs
}
