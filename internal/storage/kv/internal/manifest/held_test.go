package manifest

import (
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// sizeOf returns the size of the files of fs.
func sizeOf(fs []File) uint64 {
	var n uint64
	for _, f := range fs {
		n += f.Size
	}
	return n
}

// TestHeldBytesCountTheFilesThatOnlyHoldsKeep holds a state and a copy, and
// takes their files out of the state in two steps. HeldBytes is the size of
// the files that left the state while a hold or the copy keeps them, and 0
// after the releases.
func TestHeldBytesCountTheFilesThatOnlyHoldsKeep(t *testing.T) {
	d := mustOpen(t, vfs.NewMem())
	defer mustClose(t, d)
	e := newEngine(d, 14)
	e.mustStep(t, change{data: 3, values: 1})
	if got := d.HeldBytes(); got != 0 {
		t.Fatalf("with no hold, HeldBytes = %d, want 0", got)
	}
	held := e.state.Files()
	h := mustHold(t, d, e.state)
	c, err := d.HoldCopy()
	if err != nil {
		t.Fatal(err)
	}
	var names []base.FileName
	for _, f := range held {
		names = append(names, f.Name)
	}
	e.mustStep(t, change{data: 1, drop: names[:2]})
	if got, want := d.HeldBytes(), sizeOf(held[:2]); got != want || want == 0 {
		t.Fatalf("after the first step, HeldBytes = %d, want the %d bytes of the two files that left the state", got, want)
	}
	e.mustStep(t, change{drop: names[2:]})
	if got, want := d.HeldBytes(), sizeOf(held); got != want {
		t.Fatalf("after the second step, HeldBytes = %d, want the %d bytes of the files of the held state", got, want)
	}
	if err := h.Release(); err != nil {
		t.Fatal(err)
	}
	if got, want := d.HeldBytes(), sizeOf(held); got != want {
		t.Fatalf("while the copy holds the files, HeldBytes = %d, want %d", got, want)
	}
	if err := c.Release(); err != nil {
		t.Fatal(err)
	}
	if got := d.HeldBytes(); got != 0 {
		t.Fatalf("after the releases, HeldBytes = %d, want 0", got)
	}
}
