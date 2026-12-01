package kv

import (
	"errors"
	"testing"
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
