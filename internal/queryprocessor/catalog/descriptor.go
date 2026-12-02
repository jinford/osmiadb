package catalog

import (
	"fmt"
	"math"

	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// Descriptor is the definition of one object: a *Namespace or a *Table.
type Descriptor interface {
	// Object returns the kind and the ID of the object.
	Object() NameTarget
	validate() error
}

// Namespace is the definition of a namespace.
type Namespace struct {
	// ID is the object ID of the namespace. It is the part of the descriptor
	// key, and not a part of the value.
	ID ObjectID
}

// Object returns the kind and the ID of the namespace.
func (n *Namespace) Object() NameTarget { return NameTarget{Kind: KindNamespace, ID: n.ID} }

func (n *Namespace) validate() error {
	if n.ID == 0 {
		return fmt.Errorf("the namespace has the object ID 0")
	}
	return nil
}

// ColumnID is the ID of a column in its table. The table gives the IDs from
// 1 up, and never gives an ID twice, also after the column is dropped. A row
// holds the value of a column under its ID.
type ColumnID uint32

// IndexID is the ID of an index in its table, given like a ColumnID.
type IndexID uint32

// ConstraintID is the ID of a constraint in its table, given like a
// ColumnID. The primary key is a constraint.
type ConstraintID uint32

// KeyVersion is a version of the encoding of the keys of the rows of a table.
// A table keeps the version that it has when it is created.
type KeyVersion uint32

// KeyVersion1 is the first version of the encoding of the keys of the rows.
// After the tag and the table ID, the key of a row of a table with a tenant
// column has the tenant ID of the row. Then the key has the value of each
// column of the primary key, in the order of the key, each in the encoding
// that internal/format/keyspace gives to its kind.
const KeyVersion1 KeyVersion = 1

// NewTableKeyVersion is the version of the encoding of the keys of the rows
// that a new table gets.
const NewTableKeyVersion = KeyVersion1

// Table is the definition of a table.
type Table struct {
	// ID is the object ID of the table. It is the part of the descriptor key,
	// and not a part of the value.
	ID ObjectID
	// Columns are the columns of the table, in the order of the table.
	Columns []Column
	// PrimaryKey is the primary key of the table.
	PrimaryKey PrimaryKey
	// KeyVersion is the version of the encoding of the keys of the rows.
	KeyVersion KeyVersion
	// MaxColumnID, MaxIndexID, and MaxConstraintID are the highest IDs that
	// the table gave to a column, to an index, and to a constraint. They only
	// grow. 0 is the value before the table gives the first ID.
	MaxColumnID     ColumnID
	MaxIndexID      IndexID
	MaxConstraintID ConstraintID
	// TenantColumn is the ID of the tenant column: the column of TENANT BY.
	// It is 0 when the table has no TENANT BY. The tenant column decides the
	// tenant of each row, and the table never changes it.
	TenantColumn ColumnID
}

// Column is the definition of one column of a table.
type Column struct {
	ID   ColumnID
	Name string
	Type types.Type
}

// PrimaryKey is the primary key of a table.
type PrimaryKey struct {
	// ID is the ID of the constraint.
	ID   ConstraintID
	Name string
	// Columns are the IDs of the columns of the key, in the order of the key.
	Columns []ColumnID
}

// NewTable returns the definition of a new table with the object ID id, with
// no column and no primary key.
func NewTable(id ObjectID) *Table {
	return &Table{ID: id, KeyVersion: NewTableKeyVersion}
}

// Object returns the kind and the ID of the table.
func (t *Table) Object() NameTarget { return NameTarget{Kind: KindTable, ID: t.ID} }

// AddColumn adds a column with the name and the type to the end of the
// columns of t. The column gets the ID after t.MaxColumnID. AddColumn fails
// when t has given the highest ColumnID.
func (t *Table) AddColumn(name string, typ types.Type) (ColumnID, error) {
	if t.MaxColumnID == math.MaxUint32 {
		return 0, fmt.Errorf("add the column %q to the table %d: the table has given every column ID up to %d", name, t.ID, t.MaxColumnID)
	}
	t.MaxColumnID++
	t.Columns = append(t.Columns, Column{ID: t.MaxColumnID, Name: name, Type: typ})
	return t.MaxColumnID, nil
}

// SetPrimaryKey makes the columns columns, in that order, the primary key of
// t, with the name name. The key gets the constraint ID after
// t.MaxConstraintID. SetPrimaryKey fails when t has a primary key, or when t
// has given the highest ConstraintID. EncodeDescriptor checks the columns.
func (t *Table) SetPrimaryKey(name string, columns []ColumnID) error {
	if t.PrimaryKey.ID != 0 {
		return fmt.Errorf("set the primary key %q of the table %d: the table has the primary key %q", name, t.ID, t.PrimaryKey.Name)
	}
	if t.MaxConstraintID == math.MaxUint32 {
		return fmt.Errorf("set the primary key %q of the table %d: the table has given every constraint ID up to %d", name, t.ID, t.MaxConstraintID)
	}
	t.MaxConstraintID++
	t.PrimaryKey = PrimaryKey{ID: t.MaxConstraintID, Name: name, Columns: append([]ColumnID{}, columns...)}
	return nil
}

// HasTenant reports whether t has a tenant column. The keys of the rows of
// such a table have a tenant ID.
func (t *Table) HasTenant() bool { return t.TenantColumn != 0 }

// ColumnIndex returns the position of the column id in t.Columns. found is
// false when t has no such column.
func (t *Table) ColumnIndex(id ColumnID) (i int, found bool) {
	for i, c := range t.Columns {
		if c.ID == id {
			return i, true
		}
	}
	return 0, false
}

// ColumnIndexByName returns the position of the column name in t.Columns. found
// is false when t has no such column.
func (t *Table) ColumnIndexByName(name string) (i int, found bool) {
	for i, c := range t.Columns {
		if c.Name == name {
			return i, true
		}
	}
	return 0, false
}

// validate checks that t is a definition that a build can read and write:
// each ID is given and unique, each name is set and unique, each type and
// the key version are known, the primary key has at least one column, each a
// column of t that does not allow NULL, and the tenant column, when t has
// one, is a column of t of a kind that a tenant column can have, which does
// not allow NULL.
func (t *Table) validate() error {
	if t.ID == 0 {
		return fmt.Errorf("the table has the object ID 0")
	}
	if t.KeyVersion != KeyVersion1 {
		return fmt.Errorf("the table %d has the key version %d, which this build does not know", t.ID, t.KeyVersion)
	}
	for i, c := range t.Columns {
		switch {
		case c.ID == 0 || c.ID > t.MaxColumnID:
			return fmt.Errorf("the column %q of the table %d has the ID %d, which is not from 1 to the highest column ID %d", c.Name, t.ID, c.ID, t.MaxColumnID)
		case c.Name == "":
			return fmt.Errorf("the column %d of the table %d has no name", c.ID, t.ID)
		case !c.Type.Kind.Valid():
			return fmt.Errorf("the column %q of the table %d has a type that this build does not know", c.Name, t.ID)
		}
		for _, d := range t.Columns[:i] {
			if d.ID == c.ID {
				return fmt.Errorf("the table %d has two columns with the ID %d", t.ID, c.ID)
			}
			if d.Name == c.Name {
				return fmt.Errorf("the table %d has two columns with the name %q", t.ID, c.Name)
			}
		}
	}
	pk := t.PrimaryKey
	switch {
	case pk.ID == 0 || pk.ID > t.MaxConstraintID:
		return fmt.Errorf("the primary key %q of the table %d has the constraint ID %d, which is not from 1 to the highest constraint ID %d", pk.Name, t.ID, pk.ID, t.MaxConstraintID)
	case pk.Name == "":
		return fmt.Errorf("the primary key of the table %d has no name", t.ID)
	case len(pk.Columns) == 0:
		return fmt.Errorf("the primary key %q of the table %d has no column", pk.Name, t.ID)
	}
	for i, id := range pk.Columns {
		c, found := t.ColumnIndex(id)
		switch {
		case !found:
			return fmt.Errorf("the primary key %q of the table %d has the column ID %d, which is no column of the table", pk.Name, t.ID, id)
		case t.Columns[c].Type.Nullable:
			return fmt.Errorf("the primary key %q of the table %d has the column %q, which allows NULL", pk.Name, t.ID, t.Columns[c].Name)
		}
		for _, other := range pk.Columns[:i] {
			if other == id {
				return fmt.Errorf("the primary key %q of the table %d has the column %q twice", pk.Name, t.ID, t.Columns[c].Name)
			}
		}
	}
	if !t.HasTenant() {
		return nil
	}
	c, found := t.ColumnIndex(t.TenantColumn)
	switch {
	case !found:
		return fmt.Errorf("the table %d has the tenant column ID %d, which is no column of the table", t.ID, t.TenantColumn)
	case !tenant.ColumnKind(t.Columns[c].Type.Kind):
		return fmt.Errorf("the tenant column %q of the table %d has the type %s, which a tenant column does not have", t.Columns[c].Name, t.ID, t.Columns[c].Type)
	case t.Columns[c].Type.Nullable:
		return fmt.Errorf("the tenant column %q of the table %d allows NULL", t.Columns[c].Name, t.ID)
	}
	return nil
}

// EncodeDescriptor returns the value of the descriptor key of d. It fails
// when d is not a definition that a build can read and write.
func EncodeDescriptor(d Descriptor) ([]byte, error) {
	if d == nil {
		return nil, fmt.Errorf("encode a descriptor: the descriptor is nil")
	}
	if err := d.validate(); err != nil {
		return nil, fmt.Errorf("encode a descriptor: %w", err)
	}
	var msg internalv1.Descriptor
	switch d := d.(type) {
	case *Namespace:
		msg.Kind = &internalv1.Descriptor_Namespace{Namespace: &internalv1.NamespaceDescriptor{}}
	case *Table:
		msg.Kind = &internalv1.Descriptor_Table{Table: tableMessage(d)}
	default:
		return nil, fmt.Errorf("encode a descriptor: the descriptor has the type %T, and the descriptors are the types *Namespace and *Table", d)
	}
	value, err := marshal(&msg)
	if err != nil {
		return nil, fmt.Errorf("encode the descriptor of the %s %d: %w", d.Object().Kind, d.Object().ID, err)
	}
	return value, nil
}

// tableMessage returns the message of the definition t.
func tableMessage(t *Table) *internalv1.TableDescriptor {
	msg := &internalv1.TableDescriptor{
		Columns: make([]*internalv1.ColumnDescriptor, len(t.Columns)),
		PrimaryKey: &internalv1.PrimaryKeyDescriptor{
			ConstraintId: uint32(t.PrimaryKey.ID),
			Name:         t.PrimaryKey.Name,
			ColumnIds:    make([]uint32, len(t.PrimaryKey.Columns)),
		},
		KeyVersion:      uint32(t.KeyVersion),
		MaxColumnId:     uint32(t.MaxColumnID),
		MaxIndexId:      uint32(t.MaxIndexID),
		MaxConstraintId: uint32(t.MaxConstraintID),
		TenantColumnId:  uint32(t.TenantColumn),
	}
	for i, c := range t.Columns {
		msg.Columns[i] = &internalv1.ColumnDescriptor{
			Id:   uint32(c.ID),
			Name: c.Name,
			Type: &internalv1.ColumnType{Kind: typeKindMessage(c.Type.Kind), Nullable: c.Type.Nullable},
		}
	}
	for i, id := range t.PrimaryKey.Columns {
		msg.PrimaryKey.ColumnIds[i] = uint32(id)
	}
	return msg
}

// typeKindMessage returns the kind of the message of k. It returns the
// unspecified kind for a kind that is not valid.
func typeKindMessage(k types.Kind) internalv1.TypeKind {
	switch k {
	case types.Int64:
		return internalv1.TypeKind_TYPE_KIND_INT64
	case types.String:
		return internalv1.TypeKind_TYPE_KIND_STRING
	case types.Bool:
		return internalv1.TypeKind_TYPE_KIND_BOOL
	}
	return internalv1.TypeKind_TYPE_KIND_UNSPECIFIED
}

// typeKind returns the kind of the kind k of a message. It returns the zero
// Kind, which is not valid, for a kind that this build does not know.
func typeKind(k internalv1.TypeKind) types.Kind {
	switch k {
	case internalv1.TypeKind_TYPE_KIND_INT64:
		return types.Int64
	case internalv1.TypeKind_TYPE_KIND_STRING:
		return types.String
	case internalv1.TypeKind_TYPE_KIND_BOOL:
		return types.Bool
	case internalv1.TypeKind_TYPE_KIND_UNSPECIFIED:
	}
	return 0
}

// DecodeDescriptor decodes the value of the descriptor key of the object id.
// It fails when the value is not the definition of an object that this build
// can read and write.
func DecodeDescriptor(id ObjectID, value []byte) (Descriptor, error) {
	var msg internalv1.Descriptor
	if err := unmarshal(value, &msg); err != nil {
		return nil, fmt.Errorf("decode the descriptor of the object %d: %w", id, err)
	}
	var d Descriptor
	switch kind := msg.GetKind().(type) {
	case *internalv1.Descriptor_Namespace:
		d = &Namespace{ID: id}
	case *internalv1.Descriptor_Table:
		d = table(id, kind.Table)
	default:
		return nil, fmt.Errorf("decode the descriptor of the object %d: the descriptor has a kind that this build does not know", id)
	}
	if err := d.validate(); err != nil {
		return nil, fmt.Errorf("decode the descriptor of the object %d: %w", id, err)
	}
	return d, nil
}

// table returns the definition of the table id in msg.
func table(id ObjectID, msg *internalv1.TableDescriptor) *Table {
	t := &Table{
		ID:              id,
		KeyVersion:      KeyVersion(msg.GetKeyVersion()),
		MaxColumnID:     ColumnID(msg.GetMaxColumnId()),
		MaxIndexID:      IndexID(msg.GetMaxIndexId()),
		MaxConstraintID: ConstraintID(msg.GetMaxConstraintId()),
		TenantColumn:    ColumnID(msg.GetTenantColumnId()),
	}
	if cols := msg.GetColumns(); len(cols) > 0 {
		t.Columns = make([]Column, len(cols))
		for i, c := range cols {
			t.Columns[i] = Column{
				ID:   ColumnID(c.GetId()),
				Name: c.GetName(),
				Type: types.Type{Kind: typeKind(c.GetType().GetKind()), Nullable: c.GetType().GetNullable()},
			}
		}
	}
	pk := msg.GetPrimaryKey()
	t.PrimaryKey = PrimaryKey{ID: ConstraintID(pk.GetConstraintId()), Name: pk.GetName()}
	if ids := pk.GetColumnIds(); len(ids) > 0 {
		t.PrimaryKey.Columns = make([]ColumnID, len(ids))
		for i, c := range ids {
			t.PrimaryKey.Columns[i] = ColumnID(c)
		}
	}
	return t
}
