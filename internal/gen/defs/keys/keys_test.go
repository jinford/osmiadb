package keys

import (
	"bytes"
	"testing"
)

func TestKindOfFindsTheKindOfEachKey(t *testing.T) {
	for _, k := range kinds {
		for _, rest := range [][]byte{nil, {0x00}, {0xff, 0xff}, []byte("tenant")} {
			key := append(k.Tag(), rest...)
			got, found := KindOf(key)
			if !found || got != k {
				t.Errorf("KindOf(%x) = %q, %v, want %q", key, got.Name(), found, k.Name())
			}
			if bytes.Compare(key, k.End()) >= 0 {
				t.Errorf("the key %x of the kind %q is not before its end %x", key, k.Name(), k.End())
			}
		}
	}
}

func TestKindOfFindsNoKindOfAKeyWithNoTag(t *testing.T) {
	for _, key := range [][]byte{nil, {0x00}, {0xff}} {
		if k, found := KindOf(key); found {
			t.Errorf("KindOf(%x) = %q, want no kind", key, k.Name())
		}
	}
}

func TestTheEndOfAKindIsNoKeyOfTheKind(t *testing.T) {
	for _, k := range kinds {
		if got, found := KindOf(k.End()); found && got == k {
			t.Errorf("the end %x of the kind %q is a key of the kind", k.End(), k.Name())
		}
	}
}

func TestTagReturnsACopy(t *testing.T) {
	tag := TableRow.Tag()
	tag[0]++
	if bytes.Equal(TableRow.Tag(), tag) {
		t.Error("a change to the result of Tag changed the tag of the kind")
	}
}
