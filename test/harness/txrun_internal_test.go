package harness

import (
	"path/filepath"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
)

// The state of the run after a stop is the checkpoint of the stop with the
// committed entries after it, as the next start applies them. The leader
// can commit an entry by itself while it stops, as a removal of the expired
// records of the idempotency keys, and the WAL keeps it after the
// checkpoint.
func TestTheStateOfAStopHasTheCommitsAfterItsCheckpoint(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	stop, err := runServerLife(t.Context(), dir, 0, dataDir, func(addr string) error {
		return sendAll(t.Context(), addr, EntryGRPC, 0, 0, scriptRequests()[:opInsertA+1], &recorder{})
	})
	if err != nil {
		t.Fatal(err)
	}
	if vs := CheckStop(stop); len(vs) > 0 {
		t.Fatalf("the server stopped by itself: %v", vs)
	}
	rb, err := readCommits(t.Context(), filepath.Join(dataDir, serverWALDir), filepath.Join(dir, removedWALDir), filepath.Join(dir, "readback"))
	if err != nil {
		t.Fatal(err)
	}
	last := rb.commits[len(rb.commits)-1]
	checkpoint, err := openMachine(vfs.OS{}, filepath.Join(dataDir, serverStateDir), nil)
	if err != nil {
		t.Fatal(err)
	}
	at := checkpoint.AppliedLSN()
	if err := checkpoint.Close(); err != nil {
		t.Fatal(err)
	}
	if at != last.LSN {
		t.Fatalf("the checkpoint of the stop is at LSN %d, want the last commit at LSN %d", at, last.LSN)
	}

	// A deletion of a record of an idempotency key after the checkpoint.
	e, err := logentry.DecodeEntry(last.LSN, last.Data)
	if err != nil {
		t.Fatal(err)
	}
	tail, err := logentry.EncodeEntry(logentry.Entry{LeaderTime: e.LeaderTime, Mutations: []logentry.Mutation{logentry.TableDelete{Key: []byte("\x05\x00k")}}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := openStop(dataDir, append(rb.commits, Commit{LSN: last.LSN + 1, Data: tail}))
	if err != nil {
		t.Fatal(err)
	}
	got := m.AppliedLSN()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if got != last.LSN+1 {
		t.Errorf("the state of the stop is at LSN %d, want the commit after its checkpoint at LSN %d", got, last.LSN+1)
	}
}
