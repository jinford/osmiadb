package diskerr_test

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
)

func TestAMarkKeepsTheErrorAndItsCauses(t *testing.T) {
	cause := &fs.PathError{Op: "write", Path: "f", Err: syscall.ENOSPC}
	cases := []struct {
		name      string
		err       error
		mark, not error
	}{
		{"a failed write", diskerr.WriteFailed(cause), diskerr.ErrWriteFailed, diskerr.ErrDataCorrupted},
		{"corrupted data", diskerr.Corrupted(cause), diskerr.ErrDataCorrupted, diskerr.ErrWriteFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wrapped := fmt.Errorf("flush the store: %w", c.err)
			if !errors.Is(wrapped, c.mark) || errors.Is(wrapped, c.not) {
				t.Errorf("errors.Is(%q) reports the mark %t and the other mark %t, want only the mark", wrapped, errors.Is(wrapped, c.mark), errors.Is(wrapped, c.not))
			}
			if !errors.Is(wrapped, syscall.ENOSPC) {
				t.Errorf("errors.Is(%q, ENOSPC) = false, want the cause", wrapped)
			}
			if pe, ok := errors.AsType[*fs.PathError](wrapped); !ok || pe != cause {
				t.Errorf("errors.AsType(%q) = %v, want the cause", wrapped, pe)
			}
			if c.err.Error() != cause.Error() {
				t.Errorf("the mark has the message %q, want the message of the cause %q", c.err, cause)
			}
		})
	}
}

func TestAMarkOfNoErrorIsNoError(t *testing.T) {
	if err := diskerr.WriteFailed(nil); err != nil {
		t.Errorf("WriteFailed(nil) = %v, want nil", err)
	}
	if err := diskerr.Corrupted(nil); err != nil {
		t.Errorf("Corrupted(nil) = %v, want nil", err)
	}
}
