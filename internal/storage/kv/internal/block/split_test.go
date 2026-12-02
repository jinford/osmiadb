package block

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// TestFinishFirstWritesTheBlockOfTheFirstItemsAndKeepsTheOthers splits the
// items of a builder at each place, twice in a row. Each block has the bytes
// of a builder that got only its items, and the builder goes on with the
// items after the split as a builder that got only them.
func TestFinishFirstWritesTheBlockOfTheFirstItemsAndKeepsTheOthers(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 12))
	for range 100 {
		items := randomItems(rng, 2+rng.IntN(30))
		i := 1 + rng.IntN(len(items)-1)
		j := i + 1 + rng.IntN(len(items)-i)
		var b DataBuilder
		for _, it := range items[:j] {
			if err := b.Add(it); err != nil {
				t.Fatal(err)
			}
		}
		parts := [][]base.Item{items[:i], items[i:j], items[j:]}
		got := [][]byte{b.FinishFirst(i), b.FinishFirst(j - i)}
		if b.Len() != 0 {
			t.Fatalf("after the two splits, the builder has %d items, want none", b.Len())
		}
		for _, it := range items[j:] {
			if err := b.Add(it); err != nil {
				t.Fatalf("the builder refuses the item %d after the splits: %v", j, err)
			}
		}
		if b.Len() > 0 {
			got = append(got, b.Finish())
		}
		for k, body := range got {
			var one DataBuilder
			for _, it := range parts[k] {
				if err := one.Add(it); err != nil {
					t.Fatal(err)
				}
			}
			if want := one.Finish(); !bytes.Equal(body, want) {
				t.Fatalf("the block %d of a split of %d items at %d and %d is\n%x\nwant\n%x", k, len(items), i, j, body, want)
			}
		}
	}
}

func TestFinishFirstPanicsOutsideTheItems(t *testing.T) {
	for _, n := range []int{0, 3} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("FinishFirst(%d) of a block of 2 items did not panic", n)
				}
			}()
			var b DataBuilder
			for _, k := range []string{"a", "b"} {
				if err := b.Add(base.Item{Key: []byte(k), Kind: base.KindDelete}); err != nil {
					t.Fatal(err)
				}
			}
			b.FinishFirst(n)
		})
	}
}

// TestKeyAndPrefixLenDescribeTheItemsOfTheBuilder checks the key of each
// item, and the prefix that the first n items share against the prefix of a
// block of them.
func TestKeyAndPrefixLenDescribeTheItemsOfTheBuilder(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 14))
	for range 100 {
		items := randomItems(rng, 1+rng.IntN(30))
		var b DataBuilder
		for _, it := range items {
			if err := b.Add(it); err != nil {
				t.Fatal(err)
			}
		}
		for n := 1; n <= len(items); n++ {
			if !bytes.Equal(b.Key(n-1), items[n-1].Key) {
				t.Fatalf("Key(%d) = %q, want %q", n-1, b.Key(n-1), items[n-1].Key)
			}
			phys, sum := buildData(t, items[:n])
			d := decodeData(t, phys, sum)
			if got, want := b.PrefixLen(n), len(d.keys.prefix); got != want {
				t.Fatalf("PrefixLen(%d) = %d, and a block of the %d items has a prefix of %d bytes", n, got, n, want)
			}
		}
	}
}

// TestSizeAfterPrefixWithIsTheBlockWithoutItsPrefix builds index blocks, and
// checks SizeAfterPrefixWith against the physical block with one more
// handle, less its prefix.
func TestSizeAfterPrefixWithIsTheBlockWithoutItsPrefix(t *testing.T) {
	rng := rand.New(rand.NewPCG(15, 16))
	for range 100 {
		children := randomChildren(rng, 2+rng.IntN(30))
		var b IndexBuilder
		for k, c := range children {
			if k > 0 {
				body := buildIndex(t, children[:k+1])
				x, err := DecodeIndex(body)
				if err != nil {
					t.Fatal(err)
				}
				phys, _ := Seal(body)
				if got, want := b.SizeAfterPrefixWith(c.sep), len(phys)-len(x.keys.prefix); got != want {
					t.Fatalf("SizeAfterPrefixWith of the separator %d = %d, want %d: a block of %d bytes with a prefix of %d bytes", k, got, want, len(phys), len(x.keys.prefix))
				}
			}
			if err := b.Add(c.sep, c.handle); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestTheFixedSizesAreThoseOfTheBlocks builds blocks of one and of two items
// and handles, and checks the fixed sizes against them.
func TestTheFixedSizesAreThoseOfTheBlocks(t *testing.T) {
	var d DataBuilder
	if err := d.Add(base.Item{Key: []byte("k"), Kind: base.KindValue, Value: []byte("vv")}); err != nil {
		t.Fatal(err)
	}
	if phys, _ := Seal(d.Finish()); len(phys) != DataFixedSize+ItemFieldsSize+1+2 {
		t.Errorf("a data block of one item of 3 raw bytes has %d bytes, want %d", len(phys), DataFixedSize+ItemFieldsSize+3)
	}
	var x IndexBuilder
	for _, sep := range []string{"ab", "ac"} {
		if err := x.Add([]byte(sep), Handle{}); err != nil {
			t.Fatal(err)
		}
	}
	if x.PrefixLen() != 1 {
		t.Errorf("PrefixLen of ab and ac = %d, want 1", x.PrefixLen())
	}
	if phys, _ := Seal(x.Finish()); len(phys) != IndexFixedSize+2*HandleFieldsSize+1+2 {
		t.Errorf("an index block of ab and ac has %d bytes, want %d", len(phys), IndexFixedSize+2*HandleFieldsSize+3)
	}
}
