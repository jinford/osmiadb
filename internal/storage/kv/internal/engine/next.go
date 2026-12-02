package engine

import (
	"bytes"
	"math"
	"time"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
)

// stepKind is the kind of a step.
type stepKind int

const (
	// stepNone is no step: no row of the order holds.
	stepNone stepKind = iota
	// stepFlush is the flush of the frozen memtable.
	stepFlush
	// stepPushDown is the push-down from a level to the next one.
	stepPushDown
	// stepMergeLevel0 is the merge of level 0 into the base level.
	stepMergeLevel0
	// stepRewrite is the rewrite of a data file.
	stepRewrite
)

// String names the kind, for the messages of the tests.
func (k stepKind) String() string {
	switch k {
	case stepNone:
		return "no step"
	case stepFlush:
		return "flush"
	case stepPushDown:
		return "push-down"
	case stepMergeLevel0:
		return "merge of level 0"
	case stepRewrite:
		return "rewrite"
	}
	return "unknown step"
}

// step is a step that the order chooses: its kind, the number of the row
// that chose it, for a push-down the level from which it pushes data down,
// and for a rewrite the data file that it rewrites.
type step struct {
	kind  stepKind
	row   int
	level int
	file  base.FileName
}

// stepInput is what the next step depends on: the state, whether a frozen
// memtable waits for its flush, the time of the engine, the fixed values,
// and what comes from the state: the targets of the levels, and the counts
// of the slices.
type stepInput struct {
	state  *manifest.State
	frozen bool
	// now is the time of the engine, and floor the time that the order
	// takes for a time of a range deletion before it.
	now, floor time.Time
	fixed      *base.Fixed
	targets    levelTargets
	slices     *sliceCounts
}

// orderRow is a row of the order of the steps: its number, and the function
// that returns its step when its condition holds.
type orderRow struct {
	n    int
	take func(in *stepInput) (step, bool)
}

// order is the order of the steps: the next step is the step of the first
// row whose condition holds. The rows keep the numbers that they have in the
// whole order of the steps. The row 8 of that order rewrites a value file,
// and the engine writes no value file, so the table has no row with this
// number.
var order = [...]orderRow{
	{n: 1, take: flushRow},
	{n: 2, take: urgentRow},
	{n: 3, take: slicesRow},
	{n: 4, take: pushDownRow},
	{n: 5, take: mergeLevel0Row},
	{n: 6, take: fileSlicesRow},
	{n: 7, take: rewriteRow},
}

// nextStep returns the next step for the state s, when a frozen memtable
// waits for its flush or not, at the time now of the engine. The order takes
// a time of a range deletion before floor as floor. It reads nothing else,
// so the same state and the same times give the same step.
func nextStep(s *manifest.State, frozen bool, now, floor time.Time, f *base.Fixed) step {
	in := stepInput{state: s, frozen: frozen, now: now, floor: floor, fixed: f, targets: targetsOf(s, f)}
	rows := order[:]
	if level0First {
		rows = swapRows(rows, 4, 5)
	}
	for _, r := range rows {
		if st, ok := r.take(&in); ok {
			st.row = r.n
			return st
		}
	}
	return step{kind: stepNone}
}

// flushRow is the row 1: a frozen memtable waits, and level 0 has fewer runs
// than Level0RunsMax.
func flushRow(in *stepInput) (step, bool) {
	if !in.frozen || int64(len(in.state.Runs(0))) >= in.fixed.Level0RunsMax {
		return step{}, false
	}
	return step{kind: stepFlush}, true
}

// swapRows returns a copy of rows with the rows of the numbers a and b in
// the place of each other.
func swapRows(rows []orderRow, a, b int) []orderRow {
	out := append([]orderRow(nil), rows...)
	var i, j int
	for k, r := range out {
		switch r.n {
		case a:
			i = k
		case b:
			j = k
		}
	}
	out[i], out[j] = out[j], out[i]
	return out
}

// urgentRow is the row 2: a data file whose time of a range deletion is
// RewriteUrgentAge old or older. The rewrite is of the oldest such file.
func urgentRow(in *stepInput) (step, bool) {
	return rewriteDue(in, in.fixed.RewriteUrgentAge)
}

// slicesRow is the row 3: the state has more than ExtraSlicesMax slices. The
// rewrite is of the data file with the most slices. A rewrite of a data file
// with one slice makes no fewer slices, so the row holds only when a data
// file has more than one.
func slicesRow(in *stepInput) (step, bool) {
	c := in.counts()
	if c.total <= in.fixed.ExtraSlicesMax || c.most <= 1 {
		return step{}, false
	}
	return step{kind: stepRewrite, file: c.file}, true
}

// fileSlicesRow is the row 6: a data file has more than DataFileSlicesMax
// slices. The rewrite is of the data file with the most slices.
func fileSlicesRow(in *stepInput) (step, bool) {
	c := in.counts()
	if c.most <= in.fixed.DataFileSlicesMax {
		return step{}, false
	}
	return step{kind: stepRewrite, file: c.file}, true
}

// rewriteRow is the row 7: a data file whose time of a range deletion is
// RewriteStartAge old or older. The rewrite is of the oldest such file.
func rewriteRow(in *stepInput) (step, bool) {
	return rewriteDue(in, in.fixed.RewriteStartAge)
}

// rewriteDue returns the rewrite of the data file with the oldest time of a
// range deletion, among the data files whose time is age old or older at the
// time of the engine. A time before the floor counts as the floor. Of two
// files with the same time, the one with the smaller name comes first.
func rewriteDue(in *stepInput, age time.Duration) (step, bool) {
	var name base.FileName
	var oldest time.Time
	found := false
	for level := range manifest.NumLevels {
		for _, r := range in.state.Runs(level) {
			for _, f := range r.Files() {
				if f.RangeDeleted.IsZero() {
					continue
				}
				at := f.RangeDeleted
				if at.Before(in.floor) {
					at = in.floor
				}
				if in.now.Sub(at) < age {
					continue
				}
				if !found || at.Before(oldest) || (at.Equal(oldest) && nameBefore(f.Name, name)) {
					name, oldest, found = f.Name, at, true
				}
			}
		}
	}
	if !found {
		return step{}, false
	}
	return step{kind: stepRewrite, file: name}, true
}

// nameBefore reports whether the name of the data file a is before the name
// of the data file b. The names of data files have one extension, so the
// order of their sums is the order of the names.
func nameBefore(a, b base.FileName) bool {
	sa, sb := a.Sum(), b.Sum()
	return bytes.Compare(sa[:], sb[:]) < 0
}

// sliceCounts are the counts of the slices of a state: the total, and the
// data file with the most slices, the smallest name among the data files
// with that many.
type sliceCounts struct {
	total int64
	most  int64
	file  base.FileName
}

// counts returns the counts of the slices of the state, which it counts on
// the first call.
func (in *stepInput) counts() *sliceCounts {
	if in.slices != nil {
		return in.slices
	}
	c := &sliceCounts{}
	in.slices = c
	take := func(name base.FileName, n int64) {
		if n > c.most || (n == c.most && nameBefore(name, c.file)) {
			c.most, c.file = n, name
		}
	}
	for level := range manifest.NumLevels {
		for _, r := range in.state.Runs(level) {
			ss := r.Slices()
			c.total += int64(len(ss))
			if len(ss) == len(r.Files()) {
				// Each data file of the run has one slice.
				take(r.Files()[0].Name, 1)
				continue
			}
			n := map[base.FileName]int64{}
			for _, s := range ss {
				n[s.File]++
			}
			for _, f := range r.Files() {
				take(f.Name, n[f.Name])
			}
		}
	}
	return c
}

// pushDownRow is the row 4: a level from 1 to 5 is larger than its target.
// The push-down is from the highest such level.
func pushDownRow(in *stepInput) (step, bool) {
	for level := manifest.NumLevels - 2; level >= 1; level-- {
		if levelSize(in.state, level) > in.targets.size[level] {
			return step{kind: stepPushDown, level: level}, true
		}
	}
	return step{}, false
}

// mergeLevel0Row is the row 5: level 0 has Level0MergeRuns runs or more. A
// level 0 with no run has nothing to merge.
func mergeLevel0Row(in *stepInput) (step, bool) {
	n := int64(len(in.state.Runs(0)))
	if n == 0 || n < in.fixed.Level0MergeRuns {
		return step{}, false
	}
	return step{kind: stepMergeLevel0}, true
}

// levelTargets are the targets of the levels, from the size of level 6.
type levelTargets struct {
	// base is the base level, from 1 to 6: the merge of level 0 writes into
	// it.
	base int
	// size is the target of each level from 1 to 5, in bytes: the size of
	// level 6 divided by the multiplier to the power 6 − level, from the base
	// level, and 0 above the base level. Level 0 and level 6 have no target,
	// and their entries are 0.
	size [manifest.NumLevels]uint64
}

// targetsOf returns the targets of the levels of s. The number of the levels
// that the state uses, h, is the smallest number from 1 to 6 for which the
// size of level 6 is not more than BaseSize × LevelMultiplier^(h−1), and the
// base level is 7 − h. The product is exact, with no division that rounds;
// a product larger than the largest uint64 is the largest uint64.
func targetsOf(s *manifest.State, f *base.Fixed) levelTargets {
	last := manifest.NumLevels - 1
	size := levelSize(s, last)
	ratio := uint64(max(f.LevelMultiplier, 1))
	h := 1
	for limit := uint64(max(f.BaseSize, 0)); h < last && size > limit; h++ {
		limit = mulSat(limit, ratio)
	}
	t := levelTargets{base: manifest.NumLevels - h}
	div := uint64(1)
	for level := last - 1; level >= t.base; level-- {
		div = mulSat(div, ratio)
		t.size[level] = size / div
	}
	return t
}

// mulSat returns a × b, or the largest uint64 when the product is larger.
func mulSat(a, b uint64) uint64 {
	if b != 0 && a > math.MaxUint64/b {
		return math.MaxUint64
	}
	return a * b
}

// levelSize returns the size of the level: the sum of the sizes of the data
// files of its runs. A data file is in one run, so it counts once.
func levelSize(s *manifest.State, level int) uint64 {
	var n uint64
	for _, r := range s.Runs(level) {
		for _, f := range r.Files() {
			n += f.Size
		}
	}
	return n
}
