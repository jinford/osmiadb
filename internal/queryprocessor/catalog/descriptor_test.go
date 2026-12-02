package catalog

import (
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// someDescriptors are definitions that a build can read and write: tables
// without a tenant column, with a STRING one, and with an INT64 one in the
// primary key.
func someDescriptors(t testing.TB) []Descriptor {
	byOwner := accounts(t, 6)
	byOwner.TenantColumn = 2
	byN := composite(t, 7)
	byN.TenantColumn = 3
	return []Descriptor{&Namespace{ID: PublicID}, &Namespace{ID: math.MaxUint64}, accounts(t, 5), composite(t, 0x1234), gaps(math.MaxUint64), byOwner, byN}
}

func TestADescriptorDecodesToTheDefinitionThatWasEncoded(t *testing.T) {
	for _, d := range someDescriptors(t) {
		value, err := EncodeDescriptor(d)
		if err != nil {
			t.Fatalf("EncodeDescriptor(%+v): %v", d, err)
		}
		got, err := DecodeDescriptor(d.Object().ID, value)
		if err != nil {
			t.Fatalf("DecodeDescriptor of %+v: %v", d, err)
		}
		if !reflect.DeepEqual(got, d) {
			t.Errorf("DecodeDescriptor(EncodeDescriptor(%+v)) = %+v", d, got)
		}
	}
}

// invalidTables are changes to the table accounts that make a definition
// that a build cannot read and write.
var invalidTables = []struct {
	name   string
	change func(*Table)
}{
	{"the object ID 0", func(t *Table) { t.ID = 0 }},
	{"a key version that this build does not know", func(t *Table) { t.KeyVersion = 2 }},
	{"no key version", func(t *Table) { t.KeyVersion = 0 }},
	{"a column with the ID 0", func(t *Table) { t.Columns[1].ID = 0 }},
	{"a column ID above the highest column ID", func(t *Table) { t.MaxColumnID = 4 }},
	{"two columns with one ID", func(t *Table) { t.Columns[2].ID = t.Columns[1].ID }},
	{"two columns with one name", func(t *Table) { t.Columns[2].Name = t.Columns[1].Name }},
	{"a column with no name", func(t *Table) { t.Columns[3].Name = "" }},
	{"a column of no type", func(t *Table) { t.Columns[3].Type = types.Type{} }},
	{"a primary key with the constraint ID 0", func(t *Table) { t.PrimaryKey.ID = 0 }},
	{"a primary key above the highest constraint ID", func(t *Table) { t.MaxConstraintID = 0 }},
	{"a primary key with no name", func(t *Table) { t.PrimaryKey.Name = "" }},
	{"a primary key with no column", func(t *Table) { t.PrimaryKey.Columns = nil }},
	{"a primary key with a column that the table does not have", func(t *Table) { t.PrimaryKey.Columns = []ColumnID{6} }},
	{"a primary key with a column that allows NULL", func(t *Table) { t.PrimaryKey.Columns = []ColumnID{5} }},
	{"a primary key with a column twice", func(t *Table) { t.PrimaryKey.Columns = []ColumnID{1, 2, 1} }},
	{"a tenant column that the table does not have", func(t *Table) { t.TenantColumn = 6 }},
	{"a BOOL tenant column", func(t *Table) { t.TenantColumn = 4 }},
	{"a tenant column that allows NULL", func(t *Table) { t.TenantColumn = 5 }},
}

func TestEncodeDescriptorRefusesADefinitionThatABuildCannotUse(t *testing.T) {
	for _, c := range invalidTables {
		tbl := accounts(t, 5)
		c.change(tbl)
		if _, err := EncodeDescriptor(tbl); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}
	for name, d := range map[string]Descriptor{
		"nil":                          nil,
		"a namespace with the ID 0":    &Namespace{},
		"a table with no column":       NewTable(5),
		"a descriptor of another type": otherDescriptor{},
	} {
		if _, err := EncodeDescriptor(d); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// otherDescriptor is a Descriptor that is neither a *Namespace nor a *Table.
type otherDescriptor struct{}

func (otherDescriptor) Object() NameTarget { return NameTarget{Kind: KindTable, ID: 5} }
func (otherDescriptor) validate() error    { return nil }

func TestDecodeDescriptorRefusesAValueThatIsNoDefinitionThatABuildCanUse(t *testing.T) {
	values := map[string][]byte{
		"bytes of no message": {0xff},
		"no kind":             {},
		// The field 3 of Descriptor is no kind of this build.
		"a kind that this build does not know": {0x1a, 0x00},
	}
	for _, c := range invalidTables {
		tbl := accounts(t, 5)
		c.change(tbl)
		if tbl.ID == 0 {
			// The ID is in the key, not in the value.
			continue
		}
		values[c.name] = mustMarshal(t, &internalv1.Descriptor{Kind: &internalv1.Descriptor_Table{Table: tableMessage(tbl)}})
	}
	unknownType := tableMessage(accounts(t, 5))
	unknownType.Columns[1].Type.Kind = 99
	values["a type that this build does not know"] = mustMarshal(t, &internalv1.Descriptor{Kind: &internalv1.Descriptor_Table{Table: unknownType}})
	noPrimaryKey := tableMessage(accounts(t, 5))
	noPrimaryKey.PrimaryKey = nil
	values["no primary key"] = mustMarshal(t, &internalv1.Descriptor{Kind: &internalv1.Descriptor_Table{Table: noPrimaryKey}})
	for name, value := range values {
		if got, err := DecodeDescriptor(5, value); err == nil {
			t.Errorf("%s: DecodeDescriptor = %+v, want an error", name, got)
		}
	}
	namespace := mustMarshal(t, &internalv1.Descriptor{Kind: &internalv1.Descriptor_Namespace{Namespace: &internalv1.NamespaceDescriptor{}}})
	if got, err := DecodeDescriptor(0, namespace); err == nil {
		t.Errorf("DecodeDescriptor of a namespace at the object ID 0 = %+v, want an error", got)
	}
}

func mustMarshal(t *testing.T, msg *internalv1.Descriptor) []byte {
	t.Helper()
	value, err := marshal(msg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return value
}

func TestATableGivesIDsAboveTheHighestIDs(t *testing.T) {
	tbl := NewTable(5)
	if tbl.KeyVersion != NewTableKeyVersion {
		t.Errorf("a new table has the key version %d, want %d", tbl.KeyVersion, NewTableKeyVersion)
	}
	// The table gave the IDs up to 7 to columns and up to 2 to constraints,
	// which it dropped.
	tbl.MaxColumnID, tbl.MaxConstraintID = 7, 2
	for i, want := range []ColumnID{8, 9} {
		got, err := tbl.AddColumn([]string{"a", "b"}[i], int64Type)
		if err != nil || got != want || tbl.MaxColumnID != want {
			t.Fatalf("AddColumn = %d, %v, and the highest column ID is %d, want %d", got, err, tbl.MaxColumnID, want)
		}
	}
	if err := tbl.SetPrimaryKey("pk", []ColumnID{9}); err != nil || tbl.PrimaryKey.ID != 3 || tbl.MaxConstraintID != 3 {
		t.Fatalf("SetPrimaryKey = %v, and the key has the constraint ID %d of the highest %d, want 3", err, tbl.PrimaryKey.ID, tbl.MaxConstraintID)
	}
	if err := tbl.SetPrimaryKey("pk2", []ColumnID{8}); err == nil || tbl.PrimaryKey.Name != "pk" {
		t.Errorf("a second SetPrimaryKey = %v, and the key has the name %q", err, tbl.PrimaryKey.Name)
	}

	// Dropping the column 8 keeps the highest column ID, so the next column
	// does not get the ID 8 again.
	tbl.Columns = slices.DeleteFunc(tbl.Columns, func(c Column) bool { return c.ID == 8 })
	value, err := EncodeDescriptor(tbl)
	if err != nil {
		t.Fatalf("EncodeDescriptor: %v", err)
	}
	d, err := DecodeDescriptor(5, value)
	if err != nil {
		t.Fatalf("DecodeDescriptor: %v", err)
	}
	decoded := d.(*Table)
	if decoded.MaxColumnID != 9 || decoded.MaxConstraintID != 3 {
		t.Errorf("the decoded table has the highest column ID %d and constraint ID %d, want 9 and 3", decoded.MaxColumnID, decoded.MaxConstraintID)
	}
	if got, err := decoded.AddColumn("c", stringType); err != nil || got != 10 {
		t.Errorf("AddColumn after a drop = %d, %v, want 10", got, err)
	}

	full := NewTable(5)
	full.MaxColumnID, full.MaxConstraintID = math.MaxUint32, math.MaxUint32
	if got, err := full.AddColumn("a", int64Type); err == nil || len(full.Columns) != 0 || full.MaxColumnID != math.MaxUint32 {
		t.Errorf("AddColumn after the highest column ID = %d, %v, and the table has %d columns", got, err, len(full.Columns))
	}
	if err := full.SetPrimaryKey("pk", []ColumnID{1}); err == nil || full.PrimaryKey.ID != 0 {
		t.Errorf("SetPrimaryKey after the highest constraint ID = %v, and the key has the constraint ID %d", err, full.PrimaryKey.ID)
	}
}

func TestATableFindsItsColumns(t *testing.T) {
	tbl := gaps(5)
	for pos, c := range tbl.Columns {
		if got, found := tbl.ColumnIndex(c.ID); !found || got != pos {
			t.Errorf("ColumnIndex(%d) = %d, %v, want %d", c.ID, got, found, pos)
		}
		if got, found := tbl.ColumnIndexByName(c.Name); !found || got != pos {
			t.Errorf("ColumnIndexByName(%q) = %d, %v, want %d", c.Name, got, found, pos)
		}
	}
	if _, found := tbl.ColumnIndex(3); found {
		t.Error("ColumnIndex finds the ID 3, which no column has")
	}
	if _, found := tbl.ColumnIndexByName("c3"); found {
		t.Error("ColumnIndexByName finds the name c3, which no column has")
	}
}

// FuzzDecodeDescriptor decodes the bytes as the value of a descriptor key.
// A definition that it takes encodes and decodes to the same definition.
func FuzzDecodeDescriptor(f *testing.F) {
	for _, d := range someDescriptors(f) {
		value, err := EncodeDescriptor(d)
		if err != nil {
			f.Fatalf("EncodeDescriptor: %v", err)
		}
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value []byte) {
		d, err := DecodeDescriptor(7, value)
		if err != nil {
			return
		}
		again, err := EncodeDescriptor(d)
		if err != nil {
			t.Fatalf("EncodeDescriptor of the decoded %+v: %v", d, err)
		}
		got, err := DecodeDescriptor(7, again)
		if err != nil || !reflect.DeepEqual(got, d) {
			t.Errorf("the decoded %+v encodes and decodes to %+v, %v", d, got, err)
		}
	})
}
