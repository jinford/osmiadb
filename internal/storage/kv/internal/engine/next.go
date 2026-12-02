package engine

import (
	"math"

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
	}
	return "unknown step"
}

// step is a step that the order chooses: its kind, the number of the row
// that chose it, and, for a push-down, the level from which it pushes data
// down.
type step struct {
	kind  stepKind
	row   int
	level int
}

// stepInput is what the next step depends on: the state, whether a frozen
// memtable waits for its flush, the fixed values, and the targets of the
// levels, which come from the state.
type stepInput struct {
	state   *manifest.State
	frozen  bool
	fixed   *base.Fixed
	targets levelTargets
}

// orderRow is a row of the order of the steps: its number, and the function
// that returns its step when its condition holds.
type orderRow struct {
	n    int
	take func(in *stepInput) (step, bool)
}

// order is the order of the steps: the next step is the step of the first
// row whose condition holds. The rows keep the numbers that they have in the
// whole order of the steps. The rows 2, 3, 6, 7, and 8 of that order rewrite
// a data file or a value file, and the engine has no rewrite, so the table
// has no row with these numbers. Each goes between the rows around its
// number.
var order = [...]orderRow{
	{n: 1, take: flushRow},
	{n: 4, take: pushDownRow},
	{n: 5, take: mergeLevel0Row},
}

// nextStep returns the next step for the state s, when a frozen memtable
// waits for its flush or not. It reads nothing else, so the same state gives
// the same step.
func nextStep(s *manifest.State, frozen bool, f *base.Fixed) step {
	in := stepInput{state: s, frozen: frozen, fixed: f, targets: targetsOf(s, f)}
	rows := order[:]
	if level0First {
		rows = []orderRow{order[0], order[2], order[1]}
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
