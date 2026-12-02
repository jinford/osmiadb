package engine

import (
	"fmt"
	"testing"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
)

// nextFixed are the fixed values of the tests of the order of the steps: a
// base size of 100 bytes and a multiplier of 10, so that the targets are
// easy to read.
func nextFixed() base.Fixed {
	f := base.LoadFixed(base.NoMemoryLimit)
	f.BaseSize = 100
	f.LevelMultiplier = 10
	f.Level0RunsMax = 4
	f.Level0MergeRuns = 2
	return f
}

// shape is a hand-made state: the number of the runs of level 0, and the
// size of each level from 1 to 6, as one data file, or no run for 0.
type shape struct {
	runs  int
	sizes [manifest.NumLevels]uint64
}

// state returns the state of the shape. Its data files exist only in the
// manifest: the order of the steps reads no file.
func (sh shape) state(t *testing.T) *manifest.State {
	t.Helper()
	b := manifest.Empty().Edit()
	n := 0
	run := func(size uint64) *manifest.Run {
		n++
		name := base.FileNameOf(base.DataFile, fmt.Appendf(nil, "file %d", n))
		r, err := manifest.NewRun(
			[]base.Slice{{File: name, Range: base.RangeOf([]byte("a"), []byte("z"))}},
			[]manifest.DataFile{{Name: name, Size: size, Items: 1}},
		)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	var runs []*manifest.Run
	for range sh.runs {
		runs = append(runs, run(10))
	}
	b.SetRuns(0, runs)
	for level := 1; level < manifest.NumLevels; level++ {
		if sh.sizes[level] > 0 {
			b.SetRuns(level, []*manifest.Run{run(sh.sizes[level])})
		}
	}
	s, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// levels returns the sizes of the levels from 1 to 6 of a shape: sizes[0] is
// the size of level 1.
func levels(sizes ...uint64) [manifest.NumLevels]uint64 {
	var out [manifest.NumLevels]uint64
	copy(out[1:], sizes)
	return out
}

func TestTheOrderOfTheStepsChoosesTheFirstRowThatHolds(t *testing.T) {
	f := nextFixed()
	flush := step{kind: stepFlush, row: 1}
	merge0 := step{kind: stepMergeLevel0, row: 5}
	pushFrom := func(level int) step { return step{kind: stepPushDown, row: 4, level: level} }
	none := step{kind: stepNone}
	for _, c := range []struct {
		name   string
		sh     shape
		frozen bool
		want   step
	}{
		{"nothing to do", shape{}, false, none},
		{"row 1: a frozen memtable waits", shape{}, true, flush},
		{"row 1: level 0 has fewer runs than the most", shape{runs: 3}, true, flush},
		{"row 1 before row 5", shape{runs: 2}, true, flush},
		{"row 1 before row 4", shape{sizes: levels(0, 0, 0, 0, 1, 0)}, true, flush},
		{"a full level 0 makes the flush wait for row 5", shape{runs: 4}, true, merge0},
		{"a full level 0 makes the flush wait for row 4", shape{runs: 4, sizes: levels(0, 0, 0, 0, 1, 0)}, true, pushFrom(5)},
		{"row 5: two runs of level 0", shape{runs: 2}, false, merge0},
		{"one run of level 0 does not merge", shape{runs: 1}, false, none},
		{"row 4: data above the base level", shape{sizes: levels(0, 0, 7, 0, 0, 50)}, false, pushFrom(3)},
		{"row 4 before row 5: data above the base level", shape{runs: 2, sizes: levels(0, 0, 7, 0, 0, 50)}, false, pushFrom(3)},
		{"row 4 before row 5: the base level over its target", shape{runs: 3, sizes: levels(0, 0, 0, 0, 11, 101)}, false, pushFrom(5)},
		{"row 4 takes the highest level", shape{sizes: levels(0, 5, 0, 7, 0, 50)}, false, pushFrom(4)},
		{"row 4 takes the highest level that is over its target", shape{sizes: levels(0, 0, 0, 1001, 1000, 100_000)}, false, pushFrom(4)},
		{"an empty level 6 makes level 6 the base", shape{sizes: levels(0, 0, 0, 0, 1, 0)}, false, pushFrom(5)},
		{"an empty level 6 and level 0 merge into level 6", shape{runs: 2}, false, merge0},
		{"a level 6 at the base size has no level above", shape{sizes: levels(0, 0, 0, 0, 1, 100)}, false, pushFrom(5)},
		{"a level 6 over the base size makes level 5 the base", shape{sizes: levels(0, 0, 0, 0, 10, 101)}, false, none},
		{"a level 5 over its target", shape{sizes: levels(0, 0, 0, 0, 11, 101)}, false, pushFrom(5)},
		{"a level 6 that shrank leaves data above the base", shape{sizes: levels(0, 0, 0, 40, 30, 50)}, false, pushFrom(5)},
		{"a level 6 that shrank, and the data of level 4", shape{sizes: levels(0, 0, 0, 40, 0, 50)}, false, pushFrom(4)},
		{"each level at its target", shape{sizes: levels(100, 1000, 10_000, 100_000, 1_000_000, 10_000_001)}, false, none},
		{"level 1 over its target", shape{sizes: levels(101, 1000, 10_000, 100_000, 1_000_000, 10_000_001)}, false, pushFrom(1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := c.sh.state(t)
			if got := nextStep(s, c.frozen, &f); got != c.want {
				t.Fatalf("the next step of %+v with a frozen memtable %t is %v of row %d from level %d, want %v of row %d from level %d",
					c.sh, c.frozen, got.kind, got.row, got.level, c.want.kind, c.want.row, c.want.level)
			}
		})
	}
}

func TestTheTargetsOfTheLevelsComeFromTheSizeOfLevel6(t *testing.T) {
	f := nextFixed()
	for _, c := range []struct {
		size uint64
		base int
		// want are the targets of the levels from 1 to 5.
		want [5]uint64
	}{
		{size: 0, base: 6},
		{size: 1, base: 6},
		{size: 100, base: 6},
		{size: 101, base: 5, want: [5]uint64{0, 0, 0, 0, 10}},
		{size: 1000, base: 5, want: [5]uint64{0, 0, 0, 0, 100}},
		{size: 1001, base: 4, want: [5]uint64{0, 0, 0, 10, 100}},
		{size: 1_000_000, base: 2, want: [5]uint64{0, 100, 1000, 10_000, 100_000}},
		{size: 1_000_001, base: 1, want: [5]uint64{10, 100, 1000, 10_000, 100_000}},
		{size: 10_000_001, base: 1, want: [5]uint64{100, 1000, 10_000, 100_000, 1_000_000}},
		// The number of the levels stops at 6.
		{size: 1 << 50, base: 1, want: [5]uint64{(1 << 50) / 100_000, (1 << 50) / 10_000, (1 << 50) / 1000, (1 << 50) / 100, (1 << 50) / 10}},
	} {
		t.Run(fmt.Sprint(c.size), func(t *testing.T) {
			var sizes [manifest.NumLevels]uint64
			sizes[manifest.NumLevels-1] = c.size
			got := targetsOf(shape{sizes: sizes}.state(t), &f)
			var want [manifest.NumLevels]uint64
			copy(want[1:], c.want[:])
			if got.base != c.base || got.size != want {
				t.Fatalf("the targets of a level 6 of %d bytes are %v with the base level %d, want %v with the base level %d", c.size, got.size, got.base, want, c.base)
			}
		})
	}
}

func TestTheSizeOfALevelCountsEachDataFileOnce(t *testing.T) {
	a, b := base.FileNameOf(base.DataFile, []byte("a")), base.FileNameOf(base.DataFile, []byte("b"))
	r, err := manifest.NewRun(
		[]base.Slice{
			{File: a, Range: base.Range{Lower: []byte("a"), Upper: base.UpperAt([]byte("b"))}},
			{File: b, Range: base.Range{Lower: []byte("b"), Upper: base.UpperAt([]byte("c"))}},
			{File: a, Range: base.Range{Lower: []byte("c"), Upper: base.UpperAt([]byte("d"))}},
		},
		[]manifest.DataFile{{Name: a, Size: 100, Items: 1}, {Name: b, Size: 7, Items: 1}},
	)
	if err != nil {
		t.Fatal(err)
	}
	bld := manifest.Empty().Edit()
	bld.SetRuns(3, []*manifest.Run{r})
	s, err := bld.Build()
	if err != nil {
		t.Fatal(err)
	}
	if got := levelSize(s, 3); got != 107 {
		t.Fatalf("the size of a level with a data file of two slices is %d, want 107", got)
	}
}
