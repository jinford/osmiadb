package logentry

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
)

// key returns a key of the kind k: its tag, and then rest.
func key(k keys.Kind, rest ...byte) []byte { return append(k.Tag(), rest...) }

// The mutations that change the catalog are the writes and the deletes of
// the keys of the kinds of the catalog, and the deletes of the ranges that
// hold such a key. A range that ends at the tag of a kind of the catalog, or
// starts at its end, holds none of its keys.
func TestChangesCatalogLooksAtTheKindsOfTheKeys(t *testing.T) {
	// The tag of StatementStats comes right before the tag of Descriptor.
	if !keys.Name.Catalog() || !keys.Descriptor.Catalog() || keys.TableRow.Catalog() || keys.StatementStats.Catalog() || keys.ClusterState.Catalog() || keys.StreamEnd.Catalog() || !keys.TokenHash.Catalog() {
		t.Fatal("the classes of the kinds are not those that the test needs")
	}
	tests := []struct {
		name string
		m    Mutation
		want bool
	}{
		{"a put of a name", TablePut{Key: key(keys.Name, 1, 2), Value: []byte("v")}, true},
		{"a delete of a descriptor", TableDelete{Key: key(keys.Descriptor, 7)}, true},
		{"a put of the tag alone of the counter of the IDs", TablePut{Key: keys.IdCounter.Tag(), Value: []byte("v")}, true},
		{"a put of a row", TablePut{Key: key(keys.TableRow, 1), Value: []byte("v")}, false},
		{"a delete of a row", TableDelete{Key: key(keys.TableRow, 1)}, false},
		{"a put of a key of no kind", TablePut{Key: []byte{0xff, 1}, Value: []byte("v")}, false},
		{"a range of rows", TableDeleteRange{Lower: key(keys.TableRow, 1), Upper: key(keys.TableRow, 2)}, false},
		{"a range in the names", TableDeleteRange{Lower: key(keys.Name, 1), Upper: key(keys.Name, 2)}, true},
		{"a range that ends at the tag of the descriptors", TableDeleteRange{Lower: key(keys.StatementStats, 1), Upper: keys.Descriptor.Tag()}, false},
		{"a range that ends just after the tag of the descriptors", TableDeleteRange{Lower: key(keys.StatementStats, 1), Upper: key(keys.Descriptor, 0)}, true},
		{"a range of the kinds after the last kind of the catalog", TableDeleteRange{Lower: keys.ClusterState.Tag(), Upper: keys.StreamEnd.End()}, false},
		{"a range over every key", TableDeleteRange{Lower: []byte{0}, Upper: []byte{0xff}}, true},
		{"an append to a stream", StreamAppend{Stream: 1, Events: [][]byte{[]byte("e")}}, false},
	}
	for _, tt := range tests {
		if got := ChangesCatalog(tt.m); got != tt.want {
			t.Errorf("%s: ChangesCatalog = %v, want %v", tt.name, got, tt.want)
		}
	}
}
