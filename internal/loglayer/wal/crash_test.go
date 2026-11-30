//go:build osmiatest

package wal

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/jinford/osmiadb/internal/statemachine"
	"github.com/jinford/osmiadb/internal/vfs"
)

// savedSnapshot is a snapshot that SaveSnapshot saved, and the boundary of
// the recording at which SaveSnapshot returned.
type savedSnapshot struct {
	statemachine.Snapshot
	boundary int
}

// TestRecoversFromACrashAtEveryBoundary crashes the disk of a WAL at each
// boundary of its recording, with several fates of what the disk did not
// make durable. After each crash, Open must succeed, keep every entry and the
// snapshot that the Log reported before the crash, and keep the entries in
// order with their data. A crash never leaves data that Open takes for
// corrupted. The disk that Open leaves must then survive a second crash.
func TestRecoversFromACrashAtEveryBoundary(t *testing.T) {
	// Small segments, so that the recording starts segments, and the
	// snapshots remove some.
	opts := Options{SegmentSize: 160}
	rec := vfs.NewRecording(vfs.NewMem())
	l, err := Open(rec, dir, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// acked[i] is the boundary at which WaitCommitted returned for the entry
	// at LSN i+1.
	var acked []int
	var snaps []savedSnapshot
	n := 0
	for round := range 14 {
		// Some entries wait while the Log writes, so that some groups hold
		// more than one entry.
		first := n + 1
		for range round%4 + 1 {
			n++
			mustAppend(t, l, payload(n))
		}
		for lsn := first; lsn <= n; lsn++ {
			if err := l.WaitCommitted(t.Context(), statemachine.LSN(lsn)); err != nil {
				t.Fatalf("WaitCommitted(%d): %v", lsn, err)
			}
			acked = append(acked, len(rec.Ops()))
		}
		if round == 5 || round == 10 {
			s := statemachine.Snapshot{LSN: statemachine.LSN(n - 1), Data: fmt.Appendf(nil, "state at LSN %d", n-1)}
			if err := l.SaveSnapshot(s); err != nil {
				t.Fatalf("SaveSnapshot: %v", err)
			}
			snaps = append(snaps, savedSnapshot{s, len(rec.Ops())})
		}
	}
	mustClose(t, l)

	ops := rec.Ops()
	t.Logf("the recording has %d operations, %d entries, and %d snapshots", len(ops), n, len(snaps))
	if len(segments(t, rec)) < 2 {
		t.Fatalf("the workload left %v, want more than one segment", segments(t, rec))
	}
	crashes := []struct {
		name  string
		crash func(boundary int) vfs.Crash
	}{
		{"lose what is not durable", func(int) vfs.Crash { return vfs.LoseUnsynced }},
		{"keep what is not durable", func(int) vfs.Crash { return vfs.KeepUnsynced }},
		{"tear each write in half", func(int) vfs.Crash { return tear(func(n int) int { return n / 2 }, true) }},
		{"tear each write after one byte, and lose the names", func(int) vfs.Crash { return tear(func(int) int { return 1 }, false) }},
	}
	// Each boundary also gets crashes that keep, lose, or tear each
	// operation at random, from a few seeds.
	for seed := range uint64(8) {
		crashes = append(crashes, struct {
			name  string
			crash func(boundary int) vfs.Crash
		}{fmt.Sprintf("keep, lose, or tear at random with the seed %d", seed), func(b int) vfs.Crash {
			r := rand.New(rand.NewPCG(uint64(b), seed))
			return func(_ int, op vfs.Op) vfs.Fate {
				f := vfs.Fate{Keep: r.IntN(2) == 0}
				if f.Keep && op.Kind == vfs.OpWrite && len(op.Data) > 1 && r.IntN(2) == 0 {
					f.Torn = 1 + r.IntN(len(op.Data)-1)
				}
				return f
			}
		}})
	}
	for b := 0; b <= len(ops); b++ {
		// mustHave is the last LSN that the Log reported as committed before
		// the boundary b. snap is the last snapshot that SaveSnapshot saved
		// before it.
		mustHave := 0
		for i, a := range acked {
			if a <= b {
				mustHave = i + 1
			}
		}
		var snap statemachine.LSN
		for _, s := range snaps {
			if s.boundary <= b {
				snap = s.LSN
			}
		}
		for _, c := range crashes {
			disk, err := rec.Crash(b, c.crash(b))
			if err != nil {
				t.Fatalf("Crash at boundary %d: %v", b, err)
			}
			if err := checkRecovery(t, disk, opts, n, mustHave, snap, snaps); err != nil {
				t.Fatalf("crash at boundary %d of %d, after %v, with the fate %q: %v", b, len(ops), opBefore(ops, b), c.name, err)
			}
		}
	}
}

// afterCrash is the entry that checkRecovery appends after a crash. It is
// short, so that its frame does not cover all of a torn tail that Open did
// not cut.
var afterCrash = []byte("x")

// tear returns a Crash that keeps each operation that is not durable, and
// tears each write to cut(the size of its data). When keepNames is false, it
// loses the operations on names instead.
func tear(cut func(n int) int, keepNames bool) vfs.Crash {
	return func(_ int, op vfs.Op) vfs.Fate {
		switch {
		case op.Kind == vfs.OpWrite && len(op.Data) > 1:
			return vfs.Fate{Keep: true, Torn: max(1, min(cut(len(op.Data)), len(op.Data)-1))}
		case op.Kind == vfs.OpWrite, op.Kind == vfs.OpTruncate:
			return vfs.Fate{Keep: true}
		}
		return vfs.Fate{Keep: keepNames}
	}
}

// opBefore describes the operation before the boundary b.
func opBefore(ops []vfs.Op, b int) string {
	if b == 0 {
		return "no operation"
	}
	return ops[b-1].String()
}

// checkRecovery opens the WAL on the disk that a crash left, and checks it.
// The workload appended the entries up to LSN appended. The Log reported the
// entries up to LSN mustHave as committed, and saved the snapshot at LSN snap,
// before the crash.
func checkRecovery(t *testing.T, disk *vfs.Mem, opts Options, appended, mustHave int, snap statemachine.LSN, snaps []savedSnapshot) error {
	t.Helper()
	rec := vfs.NewRecording(disk)
	l, err := Open(rec, dir, opts)
	if err != nil {
		return fmt.Errorf("Open: %w", err)
	}
	got, err := tryCollect(t, l)
	if err != nil {
		return fmt.Errorf("Run: %w", err)
	}
	committed := int(l.CommittedLSN())
	if committed < mustHave || committed > appended {
		return fmt.Errorf("the WAL has the entries up to LSN %d, want from LSN %d to LSN %d", committed, mustHave, appended)
	}
	if err := checkState(got, committed, snap, snaps); err != nil {
		return err
	}

	// The cut of a torn tail is durable, and a new entry takes its place.
	if _, err := l.Append(t.Context(), afterCrash); err != nil {
		return fmt.Errorf("Append after the crash: %w", err)
	}
	if err := l.WaitCommitted(t.Context(), statemachine.LSN(committed+1)); err != nil {
		return fmt.Errorf("WaitCommitted after the crash: %w", err)
	}
	if err := l.Close(); err != nil {
		return fmt.Errorf("Close after the crash: %w", err)
	}
	again, err := rec.Crash(len(rec.Ops()), vfs.LoseUnsynced)
	if err != nil {
		return err
	}
	l, err = Open(again, dir, opts)
	if err != nil {
		return fmt.Errorf("Open after a second crash: %w", err)
	}
	defer func() {
		if cerr := l.Close(); cerr != nil {
			t.Errorf("Close after the second crash: %v", cerr)
		}
	}()
	got2, err := tryCollect(t, l)
	if err != nil {
		return fmt.Errorf("Run after a second crash: %w", err)
	}
	if n := len(got2.entries); n == 0 || !bytes.Equal(got2.entries[n-1], afterCrash) {
		return fmt.Errorf("after a second crash, the last entry is not the entry after the first crash: %q", got2.entries)
	}
	got2.entries = got2.entries[:len(got2.entries)-1]
	return checkState(got2, committed, snap, snaps)
}

// checkState checks that got is a snapshot that SaveSnapshot saved, at snap
// or after it, and then the entries up to LSN committed with their data.
func checkState(got collected, committed int, snap statemachine.LSN, snaps []savedSnapshot) error {
	if got.snapshot.LSN < snap {
		return fmt.Errorf("the WAL passed the snapshot at LSN %d, want the snapshot at LSN %d or one after it", got.snapshot.LSN, snap)
	}
	if got.snapshot.LSN > 0 {
		found := false
		for _, s := range snaps {
			found = found || (s.LSN == got.snapshot.LSN && bytes.Equal(s.Data, got.snapshot.Data))
		}
		if !found {
			return fmt.Errorf("the WAL passed the snapshot at LSN %d with %q, which SaveSnapshot did not save", got.snapshot.LSN, got.snapshot.Data)
		}
	}
	first := int(got.snapshot.LSN) + 1
	if want := committed - first + 1; len(got.entries) != want {
		return fmt.Errorf("the WAL passed %d entries after the snapshot at LSN %d, want %d", len(got.entries), got.snapshot.LSN, want)
	}
	for i, data := range got.entries {
		if want := payload(first + i); !bytes.Equal(data, want) {
			return fmt.Errorf("the entry at LSN %d is %q, want %q", first+i, data, want)
		}
	}
	return nil
}
