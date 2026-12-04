package engine

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/memtable"
)

// cursorRange returns the range from lower up to upper of the tests of the
// cursor. An empty upper is after every key.
func cursorRange(lower, upper string) base.Range {
	r := base.Range{Lower: []byte(lower), Upper: base.NoUpper()}
	if upper != "" {
		r.Upper = base.UpperAt([]byte(upper))
	}
	return r
}

// walked returns the keys and the values that scan gives for r.
func walked(t *testing.T, scan func(base.Range, func(k, v []byte) error) error, r base.Range) []string {
	t.Helper()
	var got []string
	if err := scan(r, func(k, v []byte) error {
		got = append(got, string(k)+"="+string(v))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// A Cursor reads each range as Scan of its snapshot reads it: the newest
// place of each key, in the memtables and in the runs, forward and back,
// and not the batches after its snapshot.
func TestACursorReadsEachRangeAsItsSnapshot(t *testing.T) {
	e := mustOpen(t, options(vfs.NewMem(), testFixed(), nil))
	var ops []memtable.Op
	for i := range 60 {
		ops = append(ops, set(fmt.Sprintf("k%03d", i), "run1"))
	}
	mustWrite(t, e, "", ops...)
	mustFlush(t, e)
	mustWrite(t, e, "", set("k010", "run2"), del("k011"), set("k0105", "run2"))
	mustFlush(t, e)
	mustWrite(t, e, "", set("k020", "mem"), del("k021"), memtable.DeleteRange(cursorRange("k030", "k035")))
	snap := mustView(t, e)
	c, err := snap.Cursor()
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, e, "", set("k012", "later"), del("k040"))
	for _, r := range [][2]string{
		{"k009", "k013"}, {"k010", "k011"}, {"k019", "k023"}, {"k028", "k037"},
		{"k050", "k050"}, {"k055", ""}, {"k000", "k002"}, {"k039", "k041"}, {"z", ""},
	} {
		rng := cursorRange(r[0], r[1])
		if got, want := walked(t, c.Scan, rng), walked(t, snap.Scan, rng); !slices.Equal(got, want) {
			t.Errorf("the cursor reads %q in [%q, %q), want %q as its snapshot", got, r[0], r[1], want)
		}
	}
	stop := errors.New("stop")
	if err := c.Scan(all, func([]byte, []byte) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("a read whose function failed = %v, want its error", err)
	}
	if got := walked(t, c.Scan, cursorRange("k000", "k001")); !slices.Equal(got, []string{"k000=run1"}) {
		t.Errorf("after a read whose function failed, the cursor reads %q, want k000", got)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

// After the Close of a Cursor, its reads and a second Close return
// ErrClosed. After the Close of its snapshot, a read returns ErrClosed, and
// so does a new Cursor of the snapshot.
func TestACursorAfterCloseReturnsErrClosed(t *testing.T) {
	e := mustOpen(t, options(vfs.NewMem(), testFixed(), nil))
	mustWrite(t, e, "", set("a", "1"))
	snap, err := e.View()
	if err != nil {
		t.Fatal(err)
	}
	closed, err := snap.Cursor()
	if err != nil {
		t.Fatal(err)
	}
	open, err := snap.Cursor()
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	calls := map[string]error{
		"a read after Close": closed.Scan(all, func([]byte, []byte) error { return nil }),
		"a second Close":     closed.Close(),
	}
	if err := snap.Close(); err != nil {
		t.Fatal(err)
	}
	calls["a read after the Close of the snapshot"] = open.Scan(all, func([]byte, []byte) error { return nil })
	_, calls["a Cursor of a closed snapshot"] = snap.Cursor()
	for name, err := range calls {
		if !errors.Is(err, ErrClosed) {
			t.Errorf("%s = %v, want %v", name, err, ErrClosed)
		}
	}
	if err := open.Close(); err != nil {
		t.Errorf("the Close of a cursor after the Close of its snapshot = %v, want nil", err)
	}
}
