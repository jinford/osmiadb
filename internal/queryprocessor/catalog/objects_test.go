package catalog

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/keyspace/keyenc"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func TestEachKeyBeginsWithTheTagOfItsKind(t *testing.T) {
	tbl := composite(t, 9)
	row, err := tbl.RowKey([]types.Value{types.StringValue("a"), types.BoolValue(true), types.Int64Value(1)})
	if err != nil {
		t.Fatalf("RowKey: %v", err)
	}
	for _, c := range []struct {
		name string
		key  []byte
		kind keys.Kind
	}{
		{"a descriptor key", DescriptorKey(9), keys.Descriptor},
		{"the name key of a table", NameKey(PublicID, "t"), keys.Name},
		{"the name key of a namespace", NameKey(NoNamespace, PublicName), keys.Name},
		{"the id_counter key", IDCounterKey(), keys.IdCounter},
		{"the key of a row", row, keys.TableRow},
	} {
		if got, found := keys.KindOf(c.key); !found || got != c.kind {
			t.Errorf("%s %x is a key of the kind %q, want %q", c.name, c.key, got.Name(), c.kind.Name())
		}
	}
	for i, kind := range []keys.Kind{keys.TableRow, keys.IndexEntry, keys.UniqueEntry, keys.AutoIncrement} {
		s := TableSpans(9)[i]
		if got, _ := keys.KindOf(s.Start); got != kind || !bytes.Equal(s.Start, keyenc.AppendUint(kind.Tag(), 9)) {
			t.Errorf("the span %d of the table 9 starts at %x, want the tag of %q and the table ID", i, s.Start, kind.Name())
		}
	}
}

func TestTheIDCounterKeyIsItsTagAlone(t *testing.T) {
	if got, want := IDCounterKey(), keys.IdCounter.Tag(); !bytes.Equal(got, want) {
		t.Errorf("IDCounterKey() = %x, want the tag %x", got, want)
	}
}

func TestCatalogKeysDecodeToTheirParts(t *testing.T) {
	ids := []ObjectID{PublicID, 2, 0xf7, 0xf8, 0x1234, math.MaxUint64}
	for _, id := range ids {
		if got, err := DecodeDescriptorKey(DescriptorKey(id)); err != nil || got != id {
			t.Errorf("DecodeDescriptorKey(DescriptorKey(%d)) = %d, %v", id, got, err)
		}
	}
	for _, ns := range append([]ObjectID{NoNamespace}, ids...) {
		for _, name := range someStrings {
			if gotNS, gotName, err := DecodeNameKey(NameKey(ns, name)); err != nil || gotNS != ns || gotName != name {
				t.Errorf("DecodeNameKey(NameKey(%d, %q)) = %d, %q, %v", ns, name, gotNS, gotName, err)
			}
		}
	}
	for name, decode := range map[string]func() error{
		"a descriptor key with a byte after the ID": func() error { _, err := DecodeDescriptorKey(append(DescriptorKey(5), 0)); return err },
		"a name key as a descriptor key":            func() error { _, err := DecodeDescriptorKey(NameKey(5, "a")); return err },
		"a descriptor key with no ID":               func() error { _, err := DecodeDescriptorKey(keys.Descriptor.Tag()); return err },
		"a name key with a byte after the name":     func() error { _, _, err := DecodeNameKey(append(NameKey(5, "a"), 0)); return err },
		"a name key with no name":                   func() error { _, _, err := DecodeNameKey(NamePrefix(5)); return err },
		"a descriptor key as a name key":            func() error { _, _, err := DecodeNameKey(DescriptorKey(5)); return err },
	} {
		if err := decode(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestTheNamesOfOneNamespaceAreOneRange(t *testing.T) {
	namespaces := []ObjectID{NoNamespace, PublicID, 2, 0xf7, 0xf8, 0x100}
	for _, a := range namespaces {
		s := Span{Start: NamePrefix(a), End: keyenc.PrefixEnd(NamePrefix(a))}
		for _, b := range namespaces {
			for _, name := range someStrings {
				if got := s.Contains(NameKey(b, name)); got != (a == b) {
					t.Errorf("the range of the names of the namespace %d holds the name %q of the namespace %d: %v", a, name, b, got)
				}
			}
		}
	}
}

func TestTheSpansOfATableHoldOnlyTheKeysOfThatTable(t *testing.T) {
	tables := []ObjectID{PublicID, 2, 0xf7, 0xf8, 0xff, 0x100, 0x101, 1 << 32, math.MaxUint64}
	for _, b := range tables {
		tbl := composite(t, b)
		// One key of each kind of the spans of a table, in their order. The
		// keys after the table ID of the kinds other than the rows are not
		// built by this package, so these have parts in the order of the
		// list: an index or constraint ID, a value, and a primary key; or a
		// column ID.
		var tableKeys [4][][]byte
		for _, pk := range [][]types.Value{
			{types.StringValue(""), types.BoolValue(false), types.Int64Value(math.MinInt64)},
			{types.StringValue("\x00"), types.BoolValue(true), types.Int64Value(0)},
			{types.StringValue("zz"), types.BoolValue(true), types.Int64Value(math.MaxInt64)},
		} {
			key, err := tbl.RowKey(pk)
			if err != nil {
				t.Fatalf("RowKey: %v", err)
			}
			tableKeys[0] = append(tableKeys[0], key)
		}
		for _, sub := range []uint64{1, 0xff} {
			for i, kind := range []keys.Kind{keys.IndexEntry, keys.UniqueEntry} {
				key := keyenc.AppendUint(keyenc.AppendUint(kind.Tag(), uint64(b)), sub)
				key = keyenc.AppendInt64(keyenc.AppendString(key, "v"), 1)
				tableKeys[1+i] = append(tableKeys[1+i], key)
			}
			tableKeys[3] = append(tableKeys[3], keyenc.AppendUint(keyenc.AppendUint(keys.AutoIncrement.Tag(), uint64(b)), sub))
		}
		for _, a := range tables {
			spans := TableSpans(a)
			if len(spans) != 4 {
				t.Fatalf("TableSpans(%d) has %d spans, want 4", a, len(spans))
			}
			if got := RowSpan(a); !bytes.Equal(got.Start, spans[0].Start) || !bytes.Equal(got.End, spans[0].End) {
				t.Errorf("RowSpan(%d) = [%x, %x), and the span of the rows of TableSpans is [%x, %x)", a, got.Start, got.End, spans[0].Start, spans[0].End)
			}
			for i, s := range spans {
				for j, ks := range tableKeys {
					for _, key := range ks {
						if got, want := s.Contains(key), a == b && i == j; got != want {
							t.Errorf("the span %d of the table %d holds the key %x of the kind %d of the table %d: %v, want %v", i, a, key, j, b, got, want)
						}
					}
				}
				for _, key := range [][]byte{DescriptorKey(b), NameKey(b, ""), IDCounterKey()} {
					if s.Contains(key) {
						t.Errorf("the span %d of the table %d holds the catalog key %x", i, a, key)
					}
				}
			}
		}
	}
}

func TestANameTargetDecodesToWhatWasEncoded(t *testing.T) {
	for _, target := range []NameTarget{{KindNamespace, PublicID}, {KindTable, 2}, {KindTable, math.MaxUint64}} {
		value, err := EncodeNameTarget(target)
		if err != nil {
			t.Fatalf("EncodeNameTarget(%v): %v", target, err)
		}
		if got, err := DecodeNameTarget(value); err != nil || got != target {
			t.Errorf("DecodeNameTarget(EncodeNameTarget(%v)) = %v, %v", target, got, err)
		}
	}
	for _, target := range []NameTarget{{KindTable, 0}, {0, 5}, {ObjectKind(9), 5}} {
		if _, err := EncodeNameTarget(target); err == nil {
			t.Errorf("EncodeNameTarget(%v): no error", target)
		}
	}
	// The field 1 is the kind, and 2 is the ID.
	for name, value := range map[string][]byte{
		"no kind and no ID":   {},
		"a kind with no ID":   {0x08, 0x02},
		"an ID with no kind":  {0x10, 0x05},
		"an unknown kind":     {0x08, 0x63, 0x10, 0x05},
		"bytes of no message": {0xff},
	} {
		if got, err := DecodeNameTarget(value); err == nil {
			t.Errorf("DecodeNameTarget of %s = %v, want an error", name, got)
		}
	}
}

func TestTheIDCounterDecodesToWhatWasEncoded(t *testing.T) {
	for _, highest := range []ObjectID{0, PublicID, 0x1234, math.MaxUint64} {
		value, err := EncodeIDCounter(highest)
		if err != nil {
			t.Fatalf("EncodeIDCounter(%d): %v", highest, err)
		}
		if got, err := DecodeIDCounter(value); err != nil || got != highest {
			t.Errorf("DecodeIDCounter(EncodeIDCounter(%d)) = %d, %v", highest, got, err)
		}
	}
	if got, err := DecodeIDCounter([]byte{0xff}); err == nil {
		t.Errorf("DecodeIDCounter of bytes of no message = %d, want an error", got)
	}
}

// The value of the counter that a writer builds from IDCounterPrefix and the
// varint of the highest ID is the value of EncodeIDCounter, for each ID of 1
// or more, and decodes to the ID.
func TestTheIDCounterPrefixAndTheVarintOfAnIDAreItsValue(t *testing.T) {
	for _, highest := range []ObjectID{PublicID, 0x7f, 0x80, 0x1234, 1 << 63, math.MaxUint64} {
		value := binary.AppendUvarint(IDCounterPrefix(), uint64(highest))
		want, err := EncodeIDCounter(highest)
		if err != nil {
			t.Fatalf("EncodeIDCounter(%d): %v", highest, err)
		}
		if !bytes.Equal(value, want) {
			t.Errorf("the value of %d from the prefix is %x, want %x", highest, value, want)
		}
		if got, err := DecodeIDCounter(value); err != nil || got != highest {
			t.Errorf("DecodeIDCounter of the value of %d from the prefix = %d, %v", highest, got, err)
		}
	}
}
