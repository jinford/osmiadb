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
		want := walked(t, snap.Scan, rng)
		if got := walked(t, c.Scan, rng); !slices.Equal(got, want) {
			t.Errorf("the cursor reads %q in [%q, %q), want %q as its snapshot", got, r[0], r[1], want)
		}
		wantRev := slices.Clone(want)
		slices.Reverse(wantRev)
		if got := walked(t, snap.ScanReverse, rng); !slices.Equal(got, wantRev) {
			t.Errorf("the snapshot reverse-reads %q in [%q, %q), want %q", got, r[0], r[1], wantRev)
		}
		if got := walked(t, c.ScanReverse, rng); !slices.Equal(got, wantRev) {
			t.Errorf("the cursor reverse-reads %q in [%q, %q), want %q", got, r[0], r[1], wantRev)
		}
	}
	stop := errors.New("stop")
	if err := c.Scan(all, func([]byte, []byte) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("a read whose function failed = %v, want its error", err)
	}
	if err := c.ScanReverse(all, func([]byte, []byte) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("a reverse read whose function failed = %v, want its error", err)
	}
	if got := walked(t, c.Scan, cursorRange("k000", "k001")); !slices.Equal(got, []string{"k000=run1"}) {
		t.Errorf("after a read whose function failed, the cursor reads %q, want k000", got)
	}
	if got := walked(t, c.ScanReverse, cursorRange("k059", "")); !slices.Equal(got, []string{"k059=run1"}) {
		t.Errorf("after a reverse read whose function failed, the cursor reverse-reads %q, want k059", got)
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
		"a read after Close":         closed.Scan(all, func([]byte, []byte) error { return nil }),
		"a reverse read after Close": closed.ScanReverse(all, func([]byte, []byte) error { return nil }),
		"a second Close":             closed.Close(),
	}
	if err := snap.Close(); err != nil {
		t.Fatal(err)
	}
	calls["a read after the Close of the snapshot"] = open.Scan(all, func([]byte, []byte) error { return nil })
	calls["a reverse read after the Close of the snapshot"] = open.ScanReverse(all, func([]byte, []byte) error { return nil })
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

// TestScanReverseHandlesEmptyKeyAndNilBounds checks empty key, nil bounds,
// single-key ranges, multi-block boundaries, shadowed versions across levels,
// and range deletions hiding older keys on Engine, Snapshot, and Cursor.
func TestScanReverseHandlesEmptyKeyAndNilBounds(t *testing.T) {
	e := mustOpen(t, options(vfs.NewMem(), testFixed(), nil))
	var ops []memtable.Op
	ops = append(ops, set("", "empty-v1"))
	for i := range 80 {
		ops = append(ops, set(fmt.Sprintf("k%03d", i), "v1"))
	}
	mustWrite(t, e, "", ops...)
	mustFlush(t, e)
	// Shadow across levels and delete some keys.
	mustWrite(t, e, "",
		set("", "empty-v2"),
		set("k000", "v2"),
		del("k001"),
		set("k079", "v2"),
	)
	mustFlush(t, e)
	// Range deletion in memtable hiding older flushed keys, plus a newer write.
	mustWrite(t, e, "",
		memtable.DeleteRange(base.Range{Lower: []byte("k010"), Upper: base.UpperAt([]byte("k070"))}),
		set("k040", "v3"),
	)
	snap := mustView(t, e)
	c, err := snap.Cursor()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	ranges := []base.Range{
		{Lower: nil, Upper: base.NoUpper()},
		{Lower: []byte{}, Upper: base.NoUpper()},
		{Lower: nil, Upper: base.UpperAt([]byte{})},
		{Lower: []byte{}, Upper: base.UpperAt([]byte{})},
		{Lower: nil, Upper: base.UpperAt([]byte{0})},
		{Lower: []byte("k040"), Upper: base.UpperAt(base.KeyAfter([]byte("k040")))},
		{Lower: []byte("k010"), Upper: base.UpperAt([]byte("k070"))},
		{Lower: []byte("k050"), Upper: base.UpperAt([]byte("k020"))},
		{Lower: []byte("k005"), Upper: base.UpperAt([]byte("k075"))},
	}
	for _, r := range ranges {
		want := walked(t, e.Scan, r)
		slices.Reverse(want)
		if got := walked(t, e.ScanReverse, r); !slices.Equal(got, want) {
			t.Errorf("Engine.ScanReverse(%v) = %q, want %q", r, got, want)
		}
		if got := walked(t, snap.ScanReverse, r); !slices.Equal(got, want) {
			t.Errorf("Snapshot.ScanReverse(%v) = %q, want %q", r, got, want)
		}
		if got := walked(t, c.ScanReverse, r); !slices.Equal(got, want) {
			t.Errorf("Cursor.ScanReverse(%v) = %q, want %q", r, got, want)
		}
	}
}
