package keyenc_test

import (
	"bytes"
	"math/rand/v2"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/types/keyenc"
)

// TestEachKindOfKeysHasAFirstPartForTheGroups finds each kind of the list of
// the kinds of keys from the keys that begin with one or two bytes, and
// checks that Group has a choice for its first part. A kind that the list
// gains fails the test until Group takes it.
func TestEachKindOfKeysHasAFirstPartForTheGroups(t *testing.T) {
	found := 0
	seen := map[string]bool{}
	for prefix := range 1 << 16 {
		for _, key := range [][]byte{{byte(prefix >> 8)}, {byte(prefix >> 8), byte(prefix)}} {
			k, ok := keys.KindOf(key)
			if !ok || seen[k.Name()] {
				continue
			}
			seen[k.Name()] = true
			found++
			if !keyenc.HasFirstPart(k) {
				t.Errorf("Group has no choice for the first part of the kind %s", k.Name())
			}
		}
	}
	if found < 18 {
		t.Errorf("the test found %d kinds of keys, want the 18 kinds of the list or more", found)
	}
}

// TestTheGroupIsTheTagAndTheFirstPart checks the group of keys of each kind
// of first part: the keys of one table share a group, and the keys of
// another table or of another kind are in other groups.
func TestTheGroupIsTheTagAndTheFirstPart(t *testing.T) {
	row := func(table uint64, pk string) []byte {
		return keyenc.AppendString(keyenc.AppendUint(keys.TableRow.Tag(), table), pk)
	}
	tenant, err := keyenc.AppendTenantID(keys.IdempotencyKey.Tag(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	noTenant, err := keyenc.AppendTenantID(keys.IdempotencyKey.Tag(), "")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		key  []byte
		want int
	}{
		{"a row of a table with a one-byte ID", row(7, "a"), 2},
		{"a row of a table with a three-byte ID", row(1000, "a"), 4},
		{"the prefix of the rows of a table", keyenc.AppendUint(keys.TableRow.Tag(), 1000), 4},
		{"an index entry", keyenc.AppendString(keyenc.AppendUint(keyenc.AppendUint(keys.IndexEntry.Tag(), 9), 2), "v"), 2},
		{"a descriptor", keyenc.AppendUint(keys.Descriptor.Tag(), 300), 4},
		{"an idempotency key with a tenant ID", append(tenant, "k1"...), 6},
		{"an idempotency key with no tenant ID", append(noTenant, "k1"...), 2},
		{"the id_counter key", keys.IdCounter.Tag(), 1},
		{"a role", append(keys.Role.Tag(), "admin"...), 1},
		{"a key of statement statistics", append(keys.StatementStats.Tag(), 1, 2, 3), 1},
		{"a key that ends inside its ID", append(keys.TableRow.Tag(), 0xf9, 1), 1},
		{"a key with an ID that is longer than its value needs", append(keys.TableRow.Tag(), 0xf8, 1, 'a'), 1},
		{"an idempotency key that ends inside its tenant ID", append(keys.IdempotencyKey.Tag(), "acme"...), 1},
		{"a key that no tag begins", []byte{0xff, 1, 2}, 0},
		{"the empty key", nil, 0},
	}
	for _, c := range cases {
		if got := keyenc.Group(c.key); got != c.want {
			t.Errorf("the group of %s, % x, is %d bytes, want %d", c.name, c.key, got, c.want)
		}
	}
	a, b, other := row(1000, "a"), row(1000, "zz"), row(1001, "a")
	if ga, gb := keyenc.Group(a), keyenc.Group(b); !bytes.Equal(a[:ga], b[:gb]) {
		t.Errorf("two rows of one table have the groups % x and % x, want one group", a[:ga], b[:gb])
	}
	if ga, gOther := keyenc.Group(a), keyenc.Group(other); bytes.Equal(a[:ga], other[:gOther]) {
		t.Errorf("the rows of two tables have the same group % x", a[:ga])
	}
}

// TestTheGroupIsAPrefixOfTheKey checks random keys: Group returns a length
// from 0 to the length of the key, the same for the same key.
func TestTheGroupIsAPrefixOfTheKey(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 10000 {
		key := make([]byte, r.IntN(12))
		for i := range key {
			key[i] = byte(r.IntN(256))
			if i == 0 {
				key[i] = byte(r.IntN(0x16))
			}
		}
		n := keyenc.Group(key)
		if n < 0 || n > len(key) || keyenc.Group(bytes.Clone(key)) != n {
			t.Fatalf("the group of % x is %d bytes, want the same length from 0 to %d", key, n, len(key))
		}
	}
}
