package kv

import (
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/osmiadb/osmia/internal/diskerr"
)

// TestTheGuardTellsTheOwnerOfTheFirstBreak breaks a guard two times. The
// guard calls the function of its owner for the first break only. While the
// function runs, the guard already holds the error, so that it holds each
// later write, and broken is still open, so that a caller that waits for
// Pebble gets the error only after the function returned.
func TestTheGuardTellsTheOwnerOfTheFirstBreak(t *testing.T) {
	first, second := errors.New("the first failure"), errors.New("the second failure")
	g := newGuard("kv")
	var told []error
	listening := g.listen(func(err error) {
		told = append(told, err)
		if got := g.failure(); !errors.Is(got, first) {
			t.Errorf("while the owner is told, the guard holds the error %v, want %v", got, first)
		}
		select {
		case <-g.broken:
			t.Error("broken closed before the owner was told")
		default:
		}
	})
	if !listening {
		t.Fatal("listen reported a break of a guard that did not break")
	}
	g.fail(first)
	g.fail(second)
	if len(told) != 1 || !errors.Is(told[0], first) {
		t.Errorf("the guard told its owner of %v, want only %v", told, first)
	}
	if got := g.failure(); !errors.Is(got, first) {
		t.Errorf("the guard holds the error %v, want %v", got, first)
	}
	select {
	case <-g.broken:
	default:
		t.Error("broken is open after the break")
	}
}

// TestTheGuardTellsNoOwnerOfABreakBeforeItListens breaks a guard before it
// has the function of its owner, as a failure while the Store opens does.
// listen reports the break, and the guard never calls the function.
func TestTheGuardTellsNoOwnerOfABreakBeforeItListens(t *testing.T) {
	g := newGuard("kv")
	g.fail(errors.New("the first failure"))
	if g.listen(func(err error) { t.Errorf("the guard told its owner of %v", err) }) {
		t.Error("listen reported no break of a guard that broke")
	}
	g.fail(errors.New("the second failure"))
}

// TestTheGuardGivesBackTheReadsThatPebbleHandles checks the reads that the
// guard gives back to Pebble at once: a read with no error, the end of a
// file, a file that does not exist, a failed read before the break, with the
// mark of corrupted data, and a failed read after the break while Pebble
// closes. Only a failed read after the break while the Store is open waits.
func TestTheGuardGivesBackTheReadsThatPebbleHandles(t *testing.T) {
	failure := errors.New("the disk failed a read")
	g := newGuard("kv")
	for _, err := range []error{nil, io.EOF, fs.ErrNotExist} {
		if got := g.read(err); !errors.Is(got, err) || errors.Is(got, diskerr.ErrDataCorrupted) {
			t.Errorf("read of %v returned %v, want it with no mark of corrupted data", err, got)
		}
	}
	if got := g.read(failure); !errors.Is(got, failure) || !errors.Is(got, diskerr.ErrDataCorrupted) {
		t.Errorf("a failed read before the break returned %v, want %v with the mark of corrupted data", got, failure)
	}
	if !g.close() {
		t.Fatal("close of a guard that did not break reported false")
	}
	g.fail(errors.New("a job of Pebble failed while Pebble closes"))
	if got := g.read(failure); !errors.Is(got, failure) || !errors.Is(got, diskerr.ErrDataCorrupted) {
		t.Errorf("a failed read after the break while Pebble closes returned %v, want %v with the mark of corrupted data", got, failure)
	}
}
