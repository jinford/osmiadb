//go:build osmiatest

package harness

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
)

// TestTheCheckOfSE10EndsTheFailureAtTheBreakOnIt fails a sync of a file of
// the storage engine, and then removes another file of the engine in each
// order against the break of the engine. A remove before the break on the
// failure is a remove of another goroutine that ran when the engine broke.
// It is no violation. A remove after that break is a violation. So is a
// remove after the failure when the engine does not break on it: it does
// not break, or it breaks with another error.
func TestTheCheckOfSE10EndsTheFailureAtTheBreakOnIt(t *testing.T) {
	const (
		remove = "remove"
		// brk breaks the engine on the failure, and other with another
		// error.
		brk   = "break"
		other = "break with another error"
	)
	cases := []struct {
		name string
		// steps run after the failure, in their order.
		steps []string
		// want is a part of the violation, or "" for no violation.
		want string
	}{
		{"a remove between the failure and the break", []string{remove, brk}, ""},
		{"a remove after the break", []string{brk, remove}, "after the storage engine broke"},
		{"a remove after the failure with no break", []string{remove}, "did not break on that failure"},
		{"a remove before a break with another error", []string{remove, other}, "did not break on that failure"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var violation string
			in, err := newInjector([]DiskFault{{Op: DiskSync, File: ".tmp", Errno: syscall.EIO}}, nil, func(what string) { violation = what })
			if err != nil {
				t.Fatal(err)
			}
			fsys := vfs.NewFault(vfs.NewMem(), in.inject)
			dir := filepath.Join("state", engineDir)
			for _, d := range []string{"state", dir} {
				if err := fsys.Mkdir(d); err != nil {
					t.Fatal(err)
				}
			}
			old, failing := filepath.Join(dir, "1.value"), filepath.Join(dir, "2.tmp")
			var failure error
			for _, name := range []string{old, failing} {
				f, err := fsys.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				err = f.Sync()
				if cerr := f.Close(); cerr != nil {
					t.Fatal(cerr)
				}
				if name == old && err != nil {
					t.Fatalf("the sync of %s failed before the fault: %v", name, err)
				}
				if name == failing && !errors.Is(err, syscall.EIO) {
					t.Fatalf("the sync of %s returned %v, want the fault %v", name, err, syscall.EIO)
				}
				failure = err
			}
			for _, step := range c.steps {
				switch step {
				case remove:
					if err := fsys.Remove(old); err != nil {
						t.Fatal(err)
					}
				case brk:
					in.broke(fmt.Errorf("sync the file %s: %w", failing, failure))
				case other:
					in.broke(errors.New("a bad checksum"))
				}
			}
			switch {
			case c.want == "" && violation != "":
				t.Errorf("the check found the violation %q, want none", violation)
			case c.want != "" && (!strings.Contains(violation, c.want) || !strings.Contains(violation, old)):
				t.Errorf("the check found the violation %q, want a violation of the remove of %s that says %q", violation, old, c.want)
			}
		})
	}
}
