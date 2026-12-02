package keyspace_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/format/keyspace/internal/keyenc"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
)

// tenantID appends the encoding of a tenant ID that has no byte 00.
func tenantID(t *testing.T, dst []byte, id string) []byte {
	t.Helper()
	out, err := keyenc.AppendTenantID(dst, id)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// must returns the key or the span of a call that must not fail.
func must[T any](t *testing.T) func(v T, err error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// TestTheKeysHaveTheBytesOfTheirParts builds a key of each shape, and
// compares it with the tag and the encodings of its parts, written here by
// hand. So a change of the generator that changes the bytes of a key fails.
func TestTheKeysHaveTheBytesOfTheirParts(t *testing.T) {
	uint := keyenc.AppendUint
	key := must[[]byte](t)
	tests := []struct {
		name      string
		got, want []byte
	}{
		{"a descriptor", keyspace.DescriptorKey(5), []byte{0x08, 0x05}},
		{"a descriptor with a large ID", keyspace.DescriptorKey(300), []byte{0x08, 0xf9, 0x01, 0x2c}},
		{"a name", keyspace.NameKey(1, "a"), []byte{0x09, 0x01, 'a', 0x00, 0x01}},
		{"the counter of the IDs", keyspace.IdCounterKey(), []byte{0x0a}},
		{"a row of a table with no tenant column", key(keyspace.TableRowPrefix(7, keyspace.NoTenant())), []byte{0x01, 0x07}},
		{"a row of a tenant", key(keyspace.TableRowPrefix(7, keyspace.ForTenant("t1"))), []byte{0x01, 0x07, 't', '1', 0x00}},
		{"an index entry of a tenant", key(keyspace.IndexEntryPrefix(7, 2, keyspace.ForTenant("t1"))), tenantID(t, uint(uint(keys.IndexEntry.Tag(), 7), 2), "t1")},
		{"a unique entry with no tenant column", key(keyspace.UniqueEntryPrefix(7, 3, keyspace.NoTenant())), uint(uint(keys.UniqueEntry.Tag(), 7), 3)},
		{"a counter of a column of a tenant", key(keyspace.AutoIncrementKey(7, 4, keyspace.ForTenant("t1"))), tenantID(t, uint(uint(keys.AutoIncrement.Tag(), 7), 4), "t1")},
		{"an idempotency key with no tenant", key(keyspace.IdempotencyKeyPrefix(keyspace.NoTenant())), []byte{0x05, 0x00}},
		{"an idempotency key of a tenant", key(keyspace.IdempotencyKeyPrefix(keyspace.ForTenant("t1"))), []byte{0x05, 't', '1', 0x00}},
		{"the state of a Consumer with no tenant", key(keyspace.ConsumerStatePrefix(9, keyspace.NoTenant())), []byte{0x0b, 0x09, 0x00}},
		{"the end of a Stream", keyspace.StreamEndKey(9), []byte{0x14, 0x09}},
		{"a kind whose parts the list does not describe", keyspace.RolePrefix(), []byte{0x0d}},
	}
	for _, tt := range tests {
		if !bytes.Equal(tt.got, tt.want) {
			t.Errorf("%s: the key is %x, want %x", tt.name, tt.got, tt.want)
		}
	}
}

// TestDecodeReturnsThePartsOfAKey reads back the parts of the keys.
func TestDecodeReturnsThePartsOfAKey(t *testing.T) {
	key := must[[]byte](t)
	if id, err := keyspace.DecodeDescriptorKey(keyspace.DescriptorKey(300)); err != nil || id != 300 {
		t.Errorf("DecodeDescriptorKey = %d, %v, want 300", id, err)
	}
	if ns, name, err := keyspace.DecodeNameKey(keyspace.NameKey(2, "a\x00b")); err != nil || ns != 2 || name != "a\x00b" {
		t.Errorf("DecodeNameKey = %d, %q, %v, want 2 and the name", ns, name, err)
	}
	row := append(key(keyspace.TableRowPrefix(7, keyspace.ForTenant("t1"))), "pk"...)
	table, tenant, rest, err := keyspace.DecodeTableRowPrefix(row, true)
	if id, ok := tenant.ID(); err != nil || table != 7 || !ok || id != "t1" || string(rest) != "pk" {
		t.Errorf("DecodeTableRowPrefix with a tenant column = %d, %q, %v, %q, %v", table, id, ok, rest, err)
	}
	row = append(key(keyspace.TableRowPrefix(7, keyspace.NoTenant())), "pk"...)
	table, tenant, rest, err = keyspace.DecodeTableRowPrefix(row, false)
	if _, ok := tenant.ID(); err != nil || table != 7 || ok || string(rest) != "pk" {
		t.Errorf("DecodeTableRowPrefix with no tenant column = %d, a tenant %v, %q, %v", table, ok, rest, err)
	}
	for _, want := range []keyspace.Tenant{keyspace.NoTenant(), keyspace.ForTenant("t1")} {
		got, rest, err := keyspace.DecodeIdempotencyKeyPrefix(append(key(keyspace.IdempotencyKeyPrefix(want)), 'k'))
		if err != nil || got != want || string(rest) != "k" {
			t.Errorf("DecodeIdempotencyKeyPrefix = %v, %q, %v, want %v", got, rest, err, want)
		}
	}
}

// TestDecodeRefusesAKeyOfAnotherShape gives the decoders keys that they must
// not read: a key of another kind, a key that ends inside a part, and a
// whole key with bytes after its last part.
func TestDecodeRefusesAKeyOfAnotherShape(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"a key of another kind", second(keyspace.DecodeDescriptorKey(keyspace.NameKey(1, "a"))), "the key does not begin with the tag of the kind"},
		{"a key that ends before its ID", second(keyspace.DecodeDescriptorKey(keys.Descriptor.Tag())), "decode a descriptor key"},
		{"a key with bytes after its last part", second(keyspace.DecodeDescriptorKey(append(keyspace.DescriptorKey(5), 0))), "the key has 1 bytes after the object ID"},
		{"a name key with no name", third(keyspace.DecodeNameKey(keyspace.NameGroupSpan(1).Start)), "decode a name key"},
		{"a row key with no end of its tenant ID", fourth(keyspace.DecodeTableRowPrefix([]byte{0x01, 0x07, 't'}, true)), "decode a table_row key"},
	}
	for _, tt := range tests {
		if tt.err == nil || !strings.Contains(tt.err.Error(), tt.want) {
			t.Errorf("%s: the error is %v, want one with %q", tt.name, tt.err, tt.want)
		}
	}
}

func second[A any](_ A, err error) error                 { return err }
func third[A, B any](_ A, _ B, err error) error          { return err }
func fourth[A, B, C any](_ A, _ B, _ C, err error) error { return err }

// TestATenantIDWithTheEndByteIsRefused checks that no key and no range takes
// a tenant ID with the byte that ends a tenant ID in a key. Such an ID would
// give a key that reads as a key of a shorter tenant ID.
func TestATenantIDWithTheEndByteIsRefused(t *testing.T) {
	bad := keyspace.ForTenant("a\x00b")
	errs := map[string]error{
		"TableRowPrefix":       second(keyspace.TableRowPrefix(1, bad)),
		"IndexEntryPrefix":     second(keyspace.IndexEntryPrefix(1, 2, bad)),
		"UniqueEntryPrefix":    second(keyspace.UniqueEntryPrefix(1, 2, bad)),
		"AutoIncrementKey":     second(keyspace.AutoIncrementKey(1, 2, bad)),
		"IdempotencyKeyPrefix": second(keyspace.IdempotencyKeyPrefix(bad)),
		"ConsumerStatePrefix":  second(keyspace.ConsumerStatePrefix(1, bad)),
		"TableRowSpan":         second(keyspace.TableRowSpan(1, bad.Scope())),
		"IdempotencyKeySpan":   second(keyspace.IdempotencyKeySpan(bad.Scope())),
	}
	for name, err := range errs {
		if err == nil {
			t.Errorf("%s took a tenant ID with the byte 00", name)
		}
	}
}

// TestTheRangeOfATenantHoldsOnlyItsKeys checks, for each kind with a tenant
// ID, that the range of one tenant holds each key of that tenant and no key
// of another, also when one tenant ID begins the other, and that the range of
// every tenant holds them all.
func TestTheRangeOfATenantHoldsOnlyItsKeys(t *testing.T) {
	type kind struct {
		name   string
		prefix func(keyspace.Tenant) ([]byte, error)
		span   func(keyspace.Scope) (keyspace.Span, error)
	}
	kinds := []kind{
		{"table_row", func(tn keyspace.Tenant) ([]byte, error) { return keyspace.TableRowPrefix(7, tn) }, func(s keyspace.Scope) (keyspace.Span, error) { return keyspace.TableRowSpan(7, s) }},
		{"index_entry", func(tn keyspace.Tenant) ([]byte, error) { return keyspace.IndexEntryPrefix(7, 2, tn) }, func(s keyspace.Scope) (keyspace.Span, error) { return keyspace.IndexEntrySpan(7, 2, s) }},
		{"unique_entry", func(tn keyspace.Tenant) ([]byte, error) { return keyspace.UniqueEntryPrefix(7, 2, tn) }, func(s keyspace.Scope) (keyspace.Span, error) { return keyspace.UniqueEntrySpan(7, 2, s) }},
		{"auto_increment", func(tn keyspace.Tenant) ([]byte, error) { return keyspace.AutoIncrementKey(7, 2, tn) }, func(s keyspace.Scope) (keyspace.Span, error) { return keyspace.AutoIncrementSpan(7, 2, s) }},
		{"idempotency_key", keyspace.IdempotencyKeyPrefix, keyspace.IdempotencyKeySpan},
		{"consumer_state", func(tn keyspace.Tenant) ([]byte, error) { return keyspace.ConsumerStatePrefix(7, tn) }, func(s keyspace.Scope) (keyspace.Span, error) { return keyspace.ConsumerStateSpan(7, s) }},
	}
	// Each ID begins the next one, or is next to it in the order of the bytes.
	ids := []string{"a", "a\x01", "aa", "ab", "b", "\xff", "\xff\xff"}
	tails := [][]byte{nil, {0x00}, {0x01}, {0xff, 0xff}}
	for _, k := range kinds {
		all, err := k.span(keyspace.AllTenants())
		if err != nil {
			t.Fatal(err)
		}
		for _, own := range ids {
			span, err := k.span(keyspace.ForTenant(own).Scope())
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				prefix, err := k.prefix(keyspace.ForTenant(id))
				if err != nil {
					t.Fatal(err)
				}
				for _, tail := range tails {
					key := append(bytes.Clone(prefix), tail...)
					if got, want := span.Contains(key), id == own; got != want {
						t.Errorf("%s: the range of the tenant %q holds the key %x of the tenant %q: %v, want %v", k.name, own, key, id, got, want)
					}
					if !all.Contains(key) {
						t.Errorf("%s: the range of every tenant does not hold the key %x of the tenant %q", k.name, key, id)
					}
				}
			}
		}
	}
}

// TestTheRangeOfAnObjectHoldsOnlyItsKeys checks that the range of one table
// holds the keys of each of its tenants, and no key of the tables next to it,
// also at the IDs where the encoding of an ID gets one byte longer.
func TestTheRangeOfAnObjectHoldsOnlyItsKeys(t *testing.T) {
	key := must[[]byte](t)
	for _, id := range []uint64{1, 0xf6, 0xf7, 0xf8, 0xff, 0x100, 0xffff, 0x10000} {
		span := keyspace.TableRowGroupSpan(id)
		for _, other := range []uint64{id - 1, id, id + 1} {
			for _, tn := range []keyspace.Tenant{keyspace.NoTenant(), keyspace.ForTenant("a"), keyspace.ForTenant("\xff")} {
				k := append(key(keyspace.TableRowPrefix(other, tn)), 0xff)
				if got, want := span.Contains(k), other == id; got != want {
					t.Errorf("the range of the table %d holds the key %x of the table %d: %v, want %v", id, k, other, got, want)
				}
			}
		}
		if index := keyspace.IndexEntryGroupSpan(id); index.Contains(span.Start) || span.Contains(index.Start) {
			t.Errorf("the range of the rows and the range of the index entries of the table %d share a key", id)
		}
	}
}

// TestGroupIDReturnsTheIDAtTheStartOfAKey reads the first part of keys of
// kinds that begin with an ID, and of kinds that do not.
func TestGroupIDReturnsTheIDAtTheStartOfAKey(t *testing.T) {
	row, err := keyspace.TableRowPrefix(300, keyspace.ForTenant("t"))
	if err != nil {
		t.Fatal(err)
	}
	if kind, id, ok := keyspace.GroupID(row); kind != keys.TableRow || id != 300 || !ok {
		t.Errorf("GroupID of a row key = %s, %d, %v, want table_row, 300, true", kind.Name(), id, ok)
	}
	for name, key := range map[string][]byte{
		"a key of a kind with no part":         keyspace.IdCounterKey(),
		"a key that begins with a tenant ID":   {0x05, 't', 0x00},
		"a key that ends before its ID":        keys.TableRow.Tag(),
		"a key that no tag begins":             {0xee},
		"a key with an ID that is not minimal": {0x01, 0xf8, 0x01},
	} {
		if _, id, ok := keyspace.GroupID(key); ok || id != 0 {
			t.Errorf("GroupID of %s = %d, %v, want 0, false", name, id, ok)
		}
	}
}
