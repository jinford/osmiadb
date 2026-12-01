package datafile

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
)

// flipOutcome is what the reads of a file with one changed byte did.
type flipOutcome struct {
	// failed is the number of reads that failed with the mark of corrupted
	// data, and Open counts as a read.
	failed int
	// wrong is the first read that returned a wrong result or an error with
	// no mark of corrupted data.
	wrong error
}

// readFlipped opens data and makes each read of checks. Each read must give
// the result of the sorted list, or fail with the mark of corrupted data.
func readFlipped(t *testing.T, data []byte, w written, checks []func(r reads) error) flipOutcome {
	t.Helper()
	var out flipOutcome
	r, d, err := openBytes(t, data, w, noCache())
	if err != nil {
		if !isCorrupted(err) {
			out.wrong = fmt.Errorf("Open: %w", err)
		}
		if d.Err() == nil {
			out.wrong = errors.New("Open failed and did not break the disk.FS")
		}
		out.failed++
		return out
	}
	for i, check := range checks {
		err := check(r)
		switch {
		case err == nil:
		case isCorrupted(err):
			out.failed++
			if d.Err() == nil {
				out.wrong = fmt.Errorf("the read %d failed and did not break the disk.FS", i)
			}
		default:
			out.wrong = fmt.Errorf("the read %d: %w", i, err)
		}
		if out.wrong != nil {
			return out
		}
	}
	return out
}

// TestAChangeOfAnyByteNeverGivesAWrongItem changes each byte of a small file
// in turn, in two ways. For each change, every read gives the right result
// or fails with the mark of corrupted data, and some read fails, because
// some read touches each byte.
func TestAChangeOfAnyByteNeverGivesAWrongItem(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 1))
	items := randomItems(rng, 24)
	w := write(t, items, testOptions())
	if r := mustOpen(t, w); r.tail.Height < 2 {
		t.Fatalf("the small file has an index of height %d, want 2 or more", r.tail.Height)
	}
	checks := readChecks(items, rng)
	for _, mask := range []byte{0x01, 0x80} {
		for at := range w.bytes {
			data := slices.Clone(w.bytes)
			data[at] ^= mask
			out := readFlipped(t, data, w, checks)
			if out.wrong != nil {
				t.Fatalf("after the byte %d of %d changed by %#02x: %v", at, len(data), mask, out.wrong)
			}
			if out.failed == 0 {
				t.Fatalf("after the byte %d of %d changed by %#02x, no read failed", at, len(data), mask)
			}
		}
	}
}

// wrongReads is a data file whose walks lose their first item, for the test
// that shows that readFlipped finds a wrong read.
type wrongReads struct{ *Reader }

func (w wrongReads) Iter(rng base.Range) *Iter {
	it := w.Reader.Iter(rng)
	it.rng.Lower = base.KeyAfter(it.rng.Lower)
	return it
}

func TestTheCheckOfAChangedFileFindsAWrongRead(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 1))
	items := randomItems(rng, 24)
	w := write(t, items, testOptions())
	checks := readChecks(items, rng)
	wrapped := make([]func(r reads) error, len(checks))
	for i, check := range checks {
		wrapped[i] = func(r reads) error { return check(wrongReads{r.(*Reader)}) }
	}
	if out := readFlipped(t, w.bytes, w, wrapped); out.wrong == nil {
		t.Fatal("the check of the reads found no wrong read in walks that lose their first item")
	}
	if out := readFlipped(t, w.bytes, w, checks); out.wrong != nil || out.failed != 0 {
		t.Fatalf("the reads of the file with no change: %+v, want no failure", out)
	}
}

func TestOpenRefusesABadFile(t *testing.T) {
	items := randomItems(rand.New(rand.NewPCG(4, 4)), 20)
	w := write(t, items, testOptions())
	for _, c := range []struct {
		name     string
		data     []byte
		checksum uint32
	}{
		{"a file shorter than a tail", w.bytes[:TailSize-1], w.res.TailChecksum},
		{"another checksum of the tail", w.bytes, w.res.TailChecksum + 1},
		{"a file with a byte in front", append([]byte{0}, w.bytes...), w.res.TailChecksum},
		{"a file with one byte less in front", w.bytes[1:], w.res.TailChecksum},
	} {
		t.Run(c.name, func(t *testing.T) {
			ww := w
			ww.res.TailChecksum = c.checksum
			_, d, err := openBytes(t, c.data, ww, noCache())
			if !isCorrupted(err) || d.Err() == nil {
				t.Fatalf("Open = %v, and the disk.FS has the error %v, want corrupted data for both", err, d.Err())
			}
		})
	}
}
