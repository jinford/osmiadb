package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The harness changes a bit of a data file of the storage engine before a
// life, and changes it back after the life. A life that writes can merge the
// file into other files, and remove it, also a life that runs no load: the
// leader removes the expired records of the idempotency keys by itself. The
// removed file has no bit to change back. A WAL segment that is gone after
// the life is a failure of the run.
func TestTheChangeOfABitOfADataFileThatTheEngineRemovedHasNothingToUndo(t *testing.T) {
	dir := t.TempDir()
	original := bytes.Repeat([]byte{0x5a}, 64)
	path := filepath.Join(dir, "1.data")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := flipEngine(dir, Flip{Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.change.undo(); err != nil {
		t.Fatalf("change back the bit of a data file: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("the data file after the change back is %x (%v), want %x", got, err, original)
	}

	if c, err = flipEngine(dir, Flip{Seed: 7}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := c.change.undo(); err != nil {
		t.Errorf("change back the bit of a data file that the engine removed: %v, want nothing to do", err)
	}

	segment := bitChange{path: filepath.Join(dir, "1.wal"), off: 0, bit: 1}
	if err := segment.undo(); err == nil {
		t.Error("the change back of the bit of a WAL segment that is gone returned no error")
	}
}
