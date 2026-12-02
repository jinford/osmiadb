package access

import (
	"bytes"
	"math"
	"testing"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func TestTheSpansOfATableBeginWithTheTagOfTheirKindAndTheTableID(t *testing.T) {
	row, err := composite(t, 9).RowKey([]types.Value{types.StringValue("a"), types.BoolValue(true), types.Int64Value(1)})
	if err != nil {
		t.Fatalf("RowKey: %v", err)
	}
	if got, found := keys.KindOf(row); !found || got != keys.TableRow {
		t.Errorf("the key of a row %x is a key of the kind %q, want %q", row, got.Name(), keys.TableRow.Name())
	}
	for i, kind := range []keys.Kind{keys.TableRow, keys.IndexEntry, keys.UniqueEntry, keys.AutoIncrement} {
		s := TableSpans(9)[i]
		if got, id, ok := keyspace.GroupID(s.Start); !ok || got != kind || id != 9 {
			t.Errorf("the span %d of the table 9 starts at %x, of the kind %q and the ID %d, want %q and 9", i, s.Start, got.Name(), id, kind.Name())
		}
	}
}

func TestTheSpansOfATableHoldOnlyTheKeysOfThatTable(t *testing.T) {
	tables := []catalog.ObjectID{catalog.PublicID, 2, 0xf7, 0xf8, 0xff, 0x100, 0x101, 1 << 32, math.MaxUint64}
	for _, b := range tables {
		tbl := composite(t, b)
		// One key of each kind of the spans of a table, in their order. The
		// bytes after the start of the keys of an index, a constraint, or a
		// column stand for the values of an entry.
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
			index, err := keyspace.IndexEntryPrefix(uint64(b), sub, keyspace.NoTenant())
			if err != nil {
				t.Fatalf("IndexEntryPrefix: %v", err)
			}
			unique, err := keyspace.UniqueEntryPrefix(uint64(b), sub, keyspace.NoTenant())
			if err != nil {
				t.Fatalf("UniqueEntryPrefix: %v", err)
			}
			counter, err := keyspace.AutoIncrementKey(uint64(b), sub, keyspace.NoTenant())
			if err != nil {
				t.Fatalf("AutoIncrementKey: %v", err)
			}
			tableKeys[1] = append(tableKeys[1], append(index, 'v', 0, 1))
			tableKeys[2] = append(tableKeys[2], append(unique, 'v', 0, 1))
			tableKeys[3] = append(tableKeys[3], counter)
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
				for _, key := range [][]byte{catalog.DescriptorKey(b), catalog.NameKey(b, ""), catalog.IDCounterKey()} {
					if s.Contains(key) {
						t.Errorf("the span %d of the table %d holds the catalog key %x", i, a, key)
					}
				}
			}
		}
	}
}
