//go:build osmiatest

package recovery_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"runtime/debug"
	"sync/atomic"
	"testing"

	"github.com/osmiadb/osmia/internal/loglayer/wal"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/testworkers"
	"github.com/osmiadb/osmia/internal/vfs"
)

// The scenario of the crash test. The WAL gets crashEntries entries. Before
// the recording, the live Machine and the Machine behind have the entries up
// to crashBehindAt. In the recording, the live Machine makes a checkpoint at
// crashCheckpointAt and a snapshot at crashSnapAt.
const crashBehindAt, crashCheckpointAt, crashSnapAt, crashEntries = 3, 6, 12, 18

// TestRecoversFromACrashAtEveryBoundaryOfTheCheckpoint records three
// Machines on the WAL. The live Machine applies entries, makes a checkpoint,
// writes a snapshot that the WAL then keeps, and closes, which makes one more
// checkpoint. A new Machine, and a Machine with a checkpoint before the
// snapshot, then restore the snapshot. The test crashes the disk at each
// boundary of the recording, with several fates of what the disk did not
// make durable, and checks each disk that these crashes leave.
//
// After each crash, the WAL and the Machines open, and the WAL passes them
// the entries after their checkpoints, or the snapshot and the entries after
// it. Each Machine then has the state digest of a replay of every committed
// entry from the empty state, and the WAL has every entry that it reported as
// committed before the crash. The live Machine never needs the snapshot,
// because the WAL drops only the entries up to its checkpoint. Nor does a
// Machine after its Restore returned. No crash leaves data that Open reports
// as corrupted.
//
// The stores of the Machines write in goroutines of their own, so the
// recording is not the same in each run. When a check fails, the test keeps
// the recording and the crash in a file. TestRecoversFromAKeptCrash checks
// the crash of such a file again.
func TestRecoversFromACrashAtEveryBoundaryOfTheCheckpoint(t *testing.T) {
	sc := recordScenario(t)
	t.Logf("the recording has %d operations", len(sc.ops))
	disks, err := sc.checkEveryCrash(t.Context())
	if err != nil {
		if failed, ok := errors.AsType[*crashFailure](err); ok {
			path, kerr := keepCrash(keepRoot(), sc.kept(failed))
			if kerr != nil {
				t.Errorf("keep the recording of the crash: %v", kerr)
			} else {
				t.Logf("the recording and the crash are in %s; check the crash again with: go test -tags osmiatest ./test/recovery -run '^TestRecoversFromAKeptCrash$' -recording=%s", path, path)
			}
		}
		t.Fatal(err)
	}
	t.Logf("the test checked %d disks for %d crashes", disks, (len(sc.ops)+1)*len(crashes))
	// Each entry has a table difference, and some have events too. Every
	// crash kept each committed entry, and kept every entry whole or not at
	// all.
	t.Log("covers invariant TX-1")
	t.Log("covers invariant TX-2")
}

// scenario is one recording of the scenario of the crash test, with what the
// check of a crash needs from it.
type scenario struct {
	rec *vfs.Recording
	ops []vfs.Op
	// acked[i] is the boundary at which the entry at LSN crashBehindAt+i+1
	// was committed.
	acked []int
	// restoredAt holds, for each Machine that restores, the boundary after
	// which its Restore returned. After it, the restore is durable.
	restoredAt map[string]int
	// digests[n] is the state digest after the first n entries.
	digests []statemachine.Digest
}

// recordScenario runs the scenario of the crash test on a new disk, and
// returns its recording.
func recordScenario(t *testing.T) *scenario {
	t.Helper()
	const behindAt, checkpointAt, snapAt, last = crashBehindAt, crashCheckpointAt, crashSnapAt, crashEntries
	all := entries(t, last)
	sc := &scenario{digests: replayDigests(t, all), restoredAt: map[string]int{}}

	// The recording starts after the first Open of each, so that its
	// boundaries are the boundaries of the checkpoints and of the restores.
	start := vfs.NewMem()
	l := openWAL(t, start)
	appendCommitted(t, l, all[:behindAt]...)
	for _, dir := range machineDirs {
		m := openMachine(t, start, dir)
		if dir != "new" {
			runTo(t, l, m, behindAt)
		}
		closeMachine(t, m)
	}
	closeWAL(t, l)
	rec := vfs.NewRecording(start)
	sc.rec = rec

	l = openWAL(t, rec)
	live := openMachine(t, rec, "live")
	appendAll := func(entries [][]byte) {
		for _, data := range entries {
			appendCommitted(t, l, data)
			sc.acked = append(sc.acked, len(rec.Ops()))
		}
	}
	appendAll(all[behindAt:checkpointAt])
	runTo(t, l, live, checkpointAt)
	if err := live.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	appendAll(all[checkpointAt:snapAt])
	runTo(t, l, live, snapAt)
	snap, err := live.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if err := l.SaveSnapshot(snap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	appendAll(all[snapAt:])
	runTo(t, l, live, last)
	closeMachine(t, live)
	for _, dir := range []string{"new", "behind"} {
		m := openMachine(t, rec, dir)
		if restored := runTo(t, l, m, snapAt); len(restored) != 1 {
			t.Fatalf("the Machine in %s restored %d snapshots, want 1", dir, len(restored))
		}
		sc.restoredAt[dir] = len(rec.Ops())
		runTo(t, l, m, last)
		closeMachine(t, m)
	}
	closeWAL(t, l)
	sc.ops = rec.Ops()
	return sc
}

// crashes are the crashes of each boundary: a name, and the fates of the
// operations that are not durable at the boundary.
var crashes = func() []namedCrash {
	cs := []namedCrash{
		{"lose what is not durable", func(int) vfs.Crash { return vfs.LoseUnsynced }},
		{"keep what is not durable", func(int) vfs.Crash { return vfs.KeepUnsynced }},
		{"keep each write in half, and lose the names", func(int) vfs.Crash { return tearHalf }},
	}
	for seed := range uint64(3) {
		cs = append(cs, namedCrash{fmt.Sprintf("keep, lose, or tear at random with the seed %d", seed), func(b int) vfs.Crash {
			return randomFate(rand.New(rand.NewPCG(uint64(b), seed)))
		}})
	}
	return cs
}()

// namedCrash is a crash of the test. crash returns the Crash for a boundary.
type namedCrash struct {
	name  string
	crash func(boundary int) vfs.Crash
}

// decidedFate is the fate that a crash decided for the operation at the
// index Op of the recording.
type decidedFate struct {
	Op   int      `json:"op"`
	Fate vfs.Fate `json:"fate"`
}

// crashFailure is the failure of the check of the disk that one crash left.
// Its message is the message of err.
type crashFailure struct {
	boundary int
	// crash is the name of the crash, and fates are the fates that it
	// decided.
	crash string
	fates []decidedFate
	// mustHave and noRestore are what the check wanted of the disk.
	mustHave  int
	noRestore map[string]bool
	err       error
}

func (f *crashFailure) Error() string { return f.err.Error() }

func (f *crashFailure) Unwrap() error { return f.err }

// mustHave returns the LSN of the last entry that the WAL reported as
// committed before the boundary b.
func (sc *scenario) mustHave(b int) int {
	lsn := crashBehindAt
	for i, a := range sc.acked {
		if a <= b {
			lsn = crashBehindAt + i + 1
		}
	}
	return lsn
}

// noRestore returns the Machines that must start after the snapshot at the
// boundary b: the live Machine, which wrote the snapshot after its
// checkpoint, and each Machine whose Restore returned.
func (sc *scenario) noRestore(b int) map[string]bool {
	no := map[string]bool{"live": true}
	for dir, at := range sc.restoredAt {
		no[dir] = at <= b
	}
	return no
}

// checkEveryCrash crashes the recording at each boundary with each of
// crashes, and checks the recovery from each disk that they leave. It
// returns the number of the disks that it checked. Its error is the
// *crashFailure of the first crash that fails the check, in the order of the
// boundaries and then of crashes.
func (sc *scenario) checkEveryCrash(ctx context.Context) (int64, error) {
	// The check of one disk opens three Machines. Their Table / State
	// layers allocate about 6 MB, and the check keeps nothing of it. With the
	// default setting, the garbage collector then runs one time or more for
	// each disk, and takes up to half of the time of the test. So the heap
	// can grow further between two collections while the checks run.
	gcPercent := debug.SetGCPercent(checkGCPercent)
	defer debug.SetGCPercent(gcPercent)

	// Each crash gets a disk of its own from the recording, and the check
	// opens a WAL and Machines of its own on it. So the boundaries do not
	// depend on each other, and they run on several goroutines.
	var disks atomic.Int64
	err := testworkers.Each(len(sc.ops)+1, func(b int) error {
		mustHave, noRestore := sc.mustHave(b), sc.noRestore(b)
		// Two crashes at one boundary that decide the same fate for each
		// operation leave the same disk, and the check depends only on the
		// disk. So the check runs one time for them. At a boundary where
		// every operation is durable, for example, each crash leaves the
		// same disk.
		checked := map[string]bool{}
		for _, c := range crashes {
			var fates []decidedFate
			decide := c.crash(b)
			disk, err := sc.rec.Crash(b, func(i int, op vfs.Op) vfs.Fate {
				f := decide(i, op)
				fates = append(fates, decidedFate{Op: i, Fate: f})
				return f
			})
			if err != nil {
				return fmt.Errorf("Crash at boundary %d: %w", b, err)
			}
			// The key has every field of each fate.
			key := fmt.Sprintf("%+v", fates)
			if checked[key] {
				continue
			}
			checked[key] = true
			disks.Add(1)
			if err := checkRecovery(ctx, disk, mustHave, sc.digests, noRestore); err != nil {
				return &crashFailure{
					boundary: b, crash: c.name, fates: fates, mustHave: mustHave, noRestore: noRestore,
					err: fmt.Errorf("crash at boundary %d of %d, after %v, with the fate %q: %w", b, len(sc.ops), opBefore(sc.ops, b), c.name, err),
				}
			}
		}
		return nil
	})
	return disks.Load(), err
}

// randomFate keeps, loses, or tears each operation at random, except that it
// keeps the names in the directory of a Table / State layer in their order.
// Pebble creates a file and then a marker file that names it, and syncs the
// directory once after both. So it relies on a file system that does not
// keep the later name without the earlier one, as a file system that
// journals its names does. The files of the WAL, of the Stream layer, and
// the checkpoint file get no such order.
func randomFate(r *rand.Rand) vfs.Crash {
	// lost holds the directories of the Table / State layer that lost a
	// name.
	lost := map[string]bool{}
	return func(_ int, op vfs.Op) vfs.Fate {
		f := vfs.Fate{Keep: r.IntN(2) == 0}
		switch op.Kind {
		case vfs.OpWrite:
			if f.Keep && len(op.Data) > 1 && r.IntN(2) == 0 {
				f.Torn = 1 + r.IntN(len(op.Data)-1)
			}
		case vfs.OpTruncate, vfs.OpSync, vfs.OpSyncDir:
		case vfs.OpCreate, vfs.OpMkdir, vfs.OpLink, vfs.OpRename, vfs.OpRemove:
			dir := filepath.Dir(op.Path)
			if filepath.Base(dir) != "kv" {
				break
			}
			if lost[dir] {
				f.Keep = false
			}
			if !f.Keep {
				lost[dir] = true
			}
		}
		return f
	}
}

// machineDirs are the directories of the Machines of the recording.
var machineDirs = []string{"live", "new", "behind"}

// checkGCPercent is the setting of the garbage collector while the test
// checks the disks: the heap can grow to 5 times the memory in use before a
// collection starts. The default is 2 times.
const checkGCPercent = 400

// tearHalf keeps the first half of each write that is not durable, and loses
// the other operations.
func tearHalf(_ int, op vfs.Op) vfs.Fate {
	if op.Kind == vfs.OpWrite && len(op.Data) > 1 {
		return vfs.Fate{Keep: true, Torn: len(op.Data) / 2}
	}
	return vfs.Fate{}
}

// opBefore describes the operation before the boundary b.
func opBefore(ops []vfs.Op, b int) string {
	if b == 0 {
		return "no operation"
	}
	return ops[b-1].String()
}

// checkRecovery opens the WAL and the Machines on the disk that a crash
// left, and runs each Machine up to the last committed entry. The WAL must
// have the entries up to LSN mustHave, and each Machine the digest of the
// replay of the committed entries from the empty state. The Machines of
// noRestore must not need the snapshot.
//
// checkRecovery runs on a goroutine that is not the one of the test. So it
// returns each failure, and fails no test.
func checkRecovery(ctx context.Context, disk *vfs.Mem, mustHave int, digests []statemachine.Digest, noRestore map[string]bool) (err error) {
	l, err := openWALOn(disk)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := l.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("Close the WAL: %w", cerr))
		}
	}()
	committed := l.CommittedLSN()
	if int(committed) < mustHave || int(committed) >= len(digests) {
		return fmt.Errorf("the WAL has the entries up to LSN %d, want from LSN %d to LSN %d", committed, mustHave, len(digests)-1)
	}
	for _, dir := range machineDirs {
		m, err := statemachine.Open(disk, dir, statemachine.Options{})
		if err != nil {
			return fmt.Errorf("open the state machine in %s: %w", dir, err)
		}
		restored, err := tryRunTo(ctx, l, m, committed)
		if err != nil {
			return errors.Join(fmt.Errorf("run the state machine in %s: %w", dir, err), m.Close())
		}
		if noRestore[dir] && len(restored) > 0 {
			return errors.Join(fmt.Errorf("the state machine in %s restored the snapshots at the LSNs %v, and its checkpoint is at the snapshot or after it", dir, restored), m.Close())
		}
		got, err := m.Digest()
		if cerr := m.Close(); cerr != nil && err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("the state machine in %s: %w", dir, err)
		}
		if got != digests[committed] {
			return fmt.Errorf("the state machine in %s has the digest %s at LSN %d, and the replay from the empty state has %s", dir, got, committed, digests[committed])
		}
	}
	return nil
}

// openWALOn opens the WAL in the directory "wal" on disk.
func openWALOn(disk vfs.FS) (*wal.Log, error) {
	l, err := wal.Open(disk, "wal", walOptions)
	if err != nil {
		return nil, fmt.Errorf("open the WAL: %w", err)
	}
	return l, nil
}

// replayDigests returns the state digest after each prefix of entries, from
// the empty state: digests[n] is the digest after the first n entries.
func replayDigests(t testing.TB, entries [][]byte) []statemachine.Digest {
	t.Helper()
	m := openMachine(t, vfs.NewMem(), "replay")
	defer closeMachine(t, m)
	digests := []statemachine.Digest{digestOf(t, m)}
	for i, data := range entries {
		if err := m.Apply(statemachine.LSN(i+1), data); err != nil {
			t.Fatalf("Apply the entry at LSN %d: %v", i+1, err)
		}
		digests = append(digests, digestOf(t, m))
	}
	return digests
}
