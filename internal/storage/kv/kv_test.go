package kv_test

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/gen/defs/storagefixed"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/kvtest"
	"github.com/osmiadb/osmia/internal/types/keyenc"
	"github.com/osmiadb/osmia/internal/vfs"
)

// The contract tests check the properties that the package documentation
// states. Each of them takes the function that opens a Store, and runs for
// each implementation of Store in impls. The tests that reach into the store
// on Pebble are in the files whose names start with pebble_.

// impl is an implementation of Store that the contract tests check.
type impl struct {
	name string
	open kvtest.Factory
	// model opens the Store of the model test. The Store on the storage
	// engine gives the runner its steps, so that the runner knows each point
	// at which batches become durable.
	model kvtest.Factory
	// namesInOrder and exact are the options NamesInOrder and Exact of the
	// model test that the implementation needs and keeps.
	namesInOrder, exact bool
	// reclaim is the time after which the space of a deleted range comes
	// back: the store on the storage engine rewrites a data file that a
	// deleted range narrowed at RewriteStartAge, and waits between the
	// rewrites at the background speed, a short time.
	reclaim time.Duration
}

// impls are the implementations of Store that the contract tests check.
var impls = []impl{
	{name: "pebble", open: kv.Open, model: kv.Open, namesInOrder: true},
	{name: "engine", open: openEngine, model: openStepped(modelFixed()), exact: true, reclaim: storagefixed.RewriteStartAge + time.Minute},
}

// openEngine opens the Store on the storage engine, on the clock of the
// operating system, which is the virtual time in a bubble of
// testing/synctest, and with the groups of the keys of the Table / State
// layer.
func openEngine(fsys vfs.FS, dir string, o kv.Options) (kv.Store, error) {
	s, err := kv.OpenEngine(fsys, dir, kv.EngineOptions{OnBroken: o.OnBroken, Clock: clock.Real{}, Group: keyenc.Group})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// modelFixed returns the fixed values of the model test of the store on the
// storage engine: small data files and blocks, so that a flush writes
// several files, and a small base size, so that the steps merge.
func modelFixed() base.Fixed {
	f := base.LoadFixed(base.NoMemoryLimit)
	f.DataFileSizeTarget = 256
	f.DataBlockSizeTarget = 64
	f.BaseSize = 1 << 10
	f.LevelMultiplier = 2
	f.OverlapMax = 4 << 10
	return f
}

// openStepped returns the function that opens the Store on the storage
// engine with the fixed values f, whose steps the runner gives. Each Store
// that it opens reads one TestClock, so the time goes on across the opens.
func openStepped(f base.Fixed) kvtest.Factory {
	c := kv.NewTestClock(time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC))
	return func(fsys vfs.FS, dir string, o kv.Options) (kv.Store, error) {
		s, err := kv.OpenEngineWith(fsys, dir, kv.EngineOptions{OnBroken: o.OnBroken, Clock: c, Group: keyenc.Group}, &f, true)
		if err != nil {
			return nil, err
		}
		return kv.SteppedStore{EngineStore: s, Clock: c}, nil
	}
}

// eachImpl runs test as a subtest for each implementation of impls, with
// the function that opens it.
func eachImpl(t *testing.T, test func(t *testing.T, f kvtest.Factory)) {
	for _, im := range impls {
		t.Run(im.name, func(t *testing.T) { test(t, im.open) })
	}
}

// open opens a Store with f in the directory "kv" on fsys. It closes the
// Store at the end of the test, unless the test closed it.
func open(t *testing.T, f kvtest.Factory, fsys vfs.FS) kv.Store {
	t.Helper()
	s, err := f(fsys, "kv", kv.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil && !errors.Is(err, kv.ErrClosed) {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// write writes the batch, and fails the test on an error.
func write(t *testing.T, s kv.Store, b *kv.Batch) {
	t.Helper()
	if err := s.Write(b); err != nil {
		t.Fatalf("Write: %v", err)
	}
}

// pair is one key and its value.
type pair struct{ key, value string }

// scan returns the pairs of s from lower up to upper.
func scan(t *testing.T, s kv.Store, lower, upper []byte) []pair {
	t.Helper()
	var got []pair
	if err := s.Scan(lower, upper, func(k, v []byte) error {
		got = append(got, pair{string(k), string(v)})
		return nil
	}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return got
}

// checkGet fails the test when the value at key is not want. A nil want
// means no value.
func checkGet(t *testing.T, s kv.Store, key string, want *string) {
	t.Helper()
	v, found, err := s.Get([]byte(key))
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	switch {
	case want == nil && found:
		t.Errorf("Get(%q) = %q, want no value", key, v)
	case want != nil && (!found || string(v) != *want):
		t.Errorf("Get(%q) = %q, %t, want %q", key, v, found, *want)
	}
}

func ptr(s string) *string { return &s }

func TestWriteKeepsTheLastWriteOfEachKey(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		s := open(t, f, vfs.NewMem())
		var b1 kv.Batch
		b1.Set([]byte("a"), []byte("1"))
		b1.Set([]byte("b"), []byte("1"))
		b1.Set([]byte("a"), []byte("2"))
		b1.Set([]byte(""), []byte(""))
		b1.Set([]byte("c"), nil)
		write(t, s, &b1)
		var b2 kv.Batch
		b2.Delete([]byte("b"))
		b2.Delete([]byte("never"))
		b2.Set([]byte("d"), []byte("1"))
		b2.Delete([]byte("d"))
		write(t, s, &b2)

		checkGet(t, s, "a", ptr("2"))
		checkGet(t, s, "b", nil)
		checkGet(t, s, "", ptr(""))
		checkGet(t, s, "c", ptr(""))
		checkGet(t, s, "d", nil)
		checkGet(t, s, "never", nil)
	})
}

func TestBatchKeepsItsOwnCopy(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		s := open(t, f, vfs.NewMem())
		key, value := []byte("k"), []byte("v")
		var b kv.Batch
		b.Set(key, value)
		key[0], value[0] = 'x', 'x'
		write(t, s, &b)
		checkGet(t, s, "k", ptr("v"))
	})
}

func TestScanGivesTheKeysInOrderFromLowerUpToUpper(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		s := open(t, f, vfs.NewMem())
		var b kv.Batch
		for _, k := range []string{"b", "a\x00", "c", "", "a", "\xff", "ab"} {
			b.Set([]byte(k), []byte("v"+k))
		}
		write(t, s, &b)
		cases := []struct {
			name         string
			lower, upper []byte
			want         []string
		}{
			{"no bounds", nil, nil, []string{"", "a", "a\x00", "ab", "b", "c", "\xff"}},
			{"a lower bound", []byte("ab"), nil, []string{"ab", "b", "c", "\xff"}},
			{"an upper bound", nil, []byte("ab"), []string{"", "a", "a\x00"}},
			{"both bounds", []byte("a"), []byte("b"), []string{"a", "a\x00", "ab"}},
			{"an empty range", []byte("b"), []byte("b"), nil},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				var keys []string
				for _, p := range scan(t, s, c.lower, c.upper) {
					keys = append(keys, p.key)
					if p.value != "v"+p.key {
						t.Errorf("the value at %q is %q, want %q", p.key, p.value, "v"+p.key)
					}
				}
				if !slices.Equal(keys, c.want) {
					t.Errorf("Scan gave the keys %q, want %q", keys, c.want)
				}
			})
		}
	})
}

// TestDeleteRangeRemovesTheKeysFromLowerUpToUpper deletes ranges, and
// writes keys in a deleted range after the delete in the same batch. The
// range keeps the later writes, and the keys outside the range, and the
// applied record.
func TestDeleteRangeRemovesTheKeysFromLowerUpToUpper(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		all := []string{"", "a", "a\x00", "ab", "b", "c", "\xff"}
		cases := []struct {
			name         string
			lower, upper []byte
			want         []string
		}{
			{"no bounds", nil, nil, nil},
			{"a lower bound", []byte("ab"), nil, []string{"", "a", "a\x00"}},
			{"an upper bound", nil, []byte("ab"), []string{"ab", "b", "c", "\xff"}},
			{"both bounds", []byte("a"), []byte("b"), []string{"", "b", "c", "\xff"}},
			{"an empty range", []byte("b"), []byte("b"), all},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				s := open(t, f, vfs.NewMem())
				var b kv.Batch
				for _, k := range all {
					b.Set([]byte(k), []byte("v"+k))
				}
				b.SetApplied([]byte("first"))
				write(t, s, &b)
				var del kv.Batch
				del.DeleteRange(c.lower, c.upper)
				write(t, s, &del)
				var keys []string
				for _, p := range scan(t, s, nil, nil) {
					keys = append(keys, p.key)
				}
				if !slices.Equal(keys, c.want) {
					t.Errorf("after DeleteRange, Scan gave the keys %q, want %q", keys, c.want)
				}
				if got, err := s.Applied(); err != nil || string(got) != "first" {
					t.Errorf("Applied = %q, %v after DeleteRange, want \"first\"", got, err)
				}
			})
		}
		t.Run("a write after the delete in the same batch", func(t *testing.T) {
			s := open(t, f, vfs.NewMem())
			var b kv.Batch
			b.Set([]byte("a"), []byte("1"))
			b.Set([]byte("b"), []byte("1"))
			write(t, s, &b)
			var again kv.Batch
			again.DeleteRange(nil, nil)
			again.Set([]byte("b"), []byte("2"))
			write(t, s, &again)
			if got, want := scan(t, s, nil, nil), []pair{{"b", "2"}}; !slices.Equal(got, want) {
				t.Errorf("Scan gave %q, want %q", got, want)
			}
		})
	})
}

func TestScanStopsAtTheErrorOfItsFunction(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		s := open(t, f, vfs.NewMem())
		var b kv.Batch
		b.Set([]byte("a"), nil)
		b.Set([]byte("b"), nil)
		write(t, s, &b)
		stop := errors.New("stop")
		calls := 0
		err := s.Scan(nil, nil, func([]byte, []byte) error {
			calls++
			return stop
		})
		if !errors.Is(err, stop) || calls != 1 {
			t.Errorf("Scan returned %v after %d calls, want %v after 1 call", err, calls, stop)
		}
	})
}

func TestAppliedRecordIsApartFromTheKeys(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		s := open(t, f, vfs.NewMem())
		if got, err := s.Applied(); err != nil || got != nil {
			t.Fatalf("Applied of a new Store = %q, %v, want nil, nil", got, err)
		}
		var b1 kv.Batch
		b1.Set([]byte("a"), []byte("1"))
		b1.SetApplied([]byte("first"))
		write(t, s, &b1)
		// A batch without a record keeps the record of the batch before it.
		var b2 kv.Batch
		b2.Set([]byte("b"), []byte("2"))
		write(t, s, &b2)
		if got, err := s.Applied(); err != nil || string(got) != "first" {
			t.Errorf("Applied = %q, %v, want \"first\", nil", got, err)
		}
		var b3 kv.Batch
		b3.SetApplied([]byte("second"))
		write(t, s, &b3)
		if got, err := s.Applied(); err != nil || string(got) != "second" {
			t.Errorf("Applied = %q, %v, want \"second\", nil", got, err)
		}
		if got, want := scan(t, s, nil, nil), []pair{{"a", "1"}, {"b", "2"}}; !slices.Equal(got, want) {
			t.Errorf("Scan = %q, want %q", got, want)
		}
	})
}

// TestCloseFlushesTheBatches writes batches, closes the Store, and opens it
// again, on a disk in memory and on the disk of the operating system.
func TestCloseFlushesTheBatches(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		disks := []struct {
			name string
			fsys vfs.FS
			dir  string
		}{
			{"memory", vfs.NewMem(), "kv"},
			{"operating system", vfs.OS{}, t.TempDir()},
		}
		for _, d := range disks {
			t.Run(d.name, func(t *testing.T) {
				s, err := f(d.fsys, d.dir, kv.Options{})
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				for i := range 3 {
					var b kv.Batch
					b.Set(fmt.Appendf(nil, "key %d", i), fmt.Appendf(nil, "value %d", i))
					b.SetApplied(fmt.Appendf(nil, "batch %d", i))
					write(t, s, &b)
				}
				if err := s.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				s, err = f(d.fsys, d.dir, kv.Options{})
				if err != nil {
					t.Fatalf("Open again: %v", err)
				}
				defer func() {
					if err := s.Close(); err != nil {
						t.Errorf("Close: %v", err)
					}
				}()
				want := []pair{{"key 0", "value 0"}, {"key 1", "value 1"}, {"key 2", "value 2"}}
				if got := scan(t, s, nil, nil); !slices.Equal(got, want) {
					t.Errorf("after Open, Scan = %q, want %q", got, want)
				}
				if got, err := s.Applied(); err != nil || !bytes.Equal(got, []byte("batch 2")) {
					t.Errorf("after Open, Applied = %q, %v, want \"batch 2\", nil", got, err)
				}
			})
		}
	})
}

func TestStoreFailsAfterClose(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		s, err := f(vfs.NewMem(), "kv", kv.Options{})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		var b kv.Batch
		b.Set([]byte("a"), nil)
		calls := map[string]error{
			"Get":     func() error { _, _, err := s.Get([]byte("a")); return err }(),
			"Scan":    s.Scan(nil, nil, func([]byte, []byte) error { return nil }),
			"Write":   s.Write(&b),
			"Applied": func() error { _, err := s.Applied(); return err }(),
			"Flush":   s.Flush(),
			"Close":   s.Close(),
		}
		for name, err := range calls {
			if !errors.Is(err, kv.ErrClosed) {
				t.Errorf("%s after Close returned %v, want %v", name, err, kv.ErrClosed)
			}
		}
	})
}

func TestOnlyOneStoreOpensADirectory(t *testing.T) {
	eachImpl(t, func(t *testing.T, f kvtest.Factory) {
		fsys := vfs.NewMem()
		open(t, f, fsys)
		if s, err := f(fsys, "kv", kv.Options{}); err == nil {
			if cerr := s.Close(); cerr != nil {
				t.Errorf("Close: %v", cerr)
			}
			t.Fatal("a second Open of the directory succeeded, want an error")
		}
	})
}
