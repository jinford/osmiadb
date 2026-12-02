package engine

import (
	"bytes"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
)

// Result is what a call of StepIfRoom did.
type Result struct {
	// Kind is the kind of the next step, and Row the row of the order that
	// chose it. Kind is StepNone when there was no step.
	Kind StepKind
	Row  int
	// MayWrite is the most bytes that the step may write: the bytes of its
	// input, and OutputFileOverhead for each file that it may write.
	MayWrite int64
	// NoRoom is true when the disk had less free space than MayWrite, so the
	// step did not run.
	NoRoom bool
	// Read and Written are the bytes of the files that the step read and
	// wrote, and Files the number of the files that it wrote, when it ran. A
	// flush reads no file.
	Read, Written uint64
	Files         int
	// Full is true for a flush of a memtable that a Write froze because it
	// was full.
	Full bool
}

// Ran reports whether the step ran.
func (r Result) Ran() bool { return r.Kind != StepNone && !r.NoRoom }

// stepBytes is what a step that ended read and wrote. The step sets it, and
// the caller of the step reads it, both with stepMu held.
type stepBytes struct {
	read, written uint64
	files         int
}

// StepIfRoom runs the next step, as Step does, when the disk has room for
// it: when its free space is at least the bytes that the step may write. It
// reads the free space after it chose the step, and before the step writes.
// When the free space is less, it runs no step, and reports NoRoom: that is
// not a failure. A disk whose file system cannot read its free space has
// room. A failed read of the free space breaks the engine.
func (e *Engine) StepIfRoom() (Result, error) {
	e.stepMu.Lock()
	defer e.stepMu.Unlock()
	return e.step(true)
}

// room reports whether the disk of the engine has at least need bytes of
// free space.
func (e *Engine) room(need int64) (bool, error) {
	avail, ok, err := e.fs.Avail(e.path)
	if err != nil {
		return false, err
	}
	return !ok || avail >= uint64(max(need, 0)), nil
}

// mayWrite returns the most bytes that the step st on the state cur may
// write, with the frozen memtable f: the bytes of its input, and
// OutputFileOverhead for each file that it may write. The input of a flush
// is the memory of its memtable, of a merge the data files that it
// rewrites, and of a rewrite its file.
func (e *Engine) mayWrite(cur *manifest.State, st step, f *mem) int64 {
	switch st.kind {
	case StepFlush:
		return e.bound(uint64(max(f.m.Size(), 0)), 0)
	case StepMergeLevel0, StepPushDown:
		var p *mergePlan
		if st.kind == StepMergeLevel0 {
			p = e.planLevel0(cur, targetsOf(cur, &e.fixed).base)
		} else {
			p = e.planPushDown(cur, st.level)
		}
		var in uint64
		var ss []base.Slice
		inputs := map[base.FileName]bool{}
		for i := range p.sources {
			for _, x := range p.sources[i].inputs {
				inputs[x.file.Name] = true
				if !x.moved {
					in += x.file.Size
					ss = append(ss, x.slices...)
				}
			}
		}
		return e.bound(in, cutsIn(cur, p.to, spanOf(ss), inputs))
	case StepRewrite:
		if at, r, ok := findFile(cur, st.file); ok {
			in := filesOf(r, func(n base.FileName) bool { return n == st.file })[0]
			return e.rewriteBound(cur, at, r, in)
		}
	case StepRewriteValue:
		if vf, ok := cur.ValueFile(st.value); ok {
			return e.bound(vf.Size, 0)
		}
	case StepNone:
	}
	return e.bound(0, 0)
}

// rewriteBound returns the most bytes that the rewrite of the data file in,
// at the place at in the run r of cur, may write.
func (e *Engine) rewriteBound(cur *manifest.State, at place, r *manifest.Run, in *input) int64 {
	span := spanOf(in.slices)
	cuts := len(slicesIn(r, span)) - len(in.slices)
	if at.level > 0 {
		cuts += len(overlapping(runOf(cur, at.level+1), []base.Slice{{Range: span}}))
	}
	return e.bound(in.file.Size, cuts)
}

// bound returns the bytes of the input in, and OutputFileOverhead for each
// file that a step with the input may write. A step starts a new data file at
// DataFileSizeTarget, and at each of the cuts: a slice of the destination
// that lies in the range of the input and is not an input, and a data file
// of the level after the destination that overlaps that range. It starts a
// new value file at ValueFileSizeTarget, and for each group of at least
// ValueSplitMin bytes. The last data file and the last value file can be
// short.
func (e *Engine) bound(in uint64, cuts int) int64 {
	per := func(target int64) uint64 { return in / uint64(max(target, 1)) }
	files := per(e.fixed.DataFileSizeTarget) + per(e.fixed.ValueFileSizeTarget) + per(e.fixed.ValueSplitMin) + uint64(max(cuts, 0)) + 2
	overhead := uint64(max(e.fixed.OutputFileOverhead, 0))
	if noFileOverhead {
		overhead = 0
	}
	total := addSat(in, mulSat(files, overhead))
	return int64(min(total, math.MaxInt64))
}

// addSat returns a + b, or the largest uint64 when the sum is larger.
func addSat(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

// spanOf returns the range from the lower bound of the first of ss up to the
// upper bound of the last of ss, which are in the order of their keys. It is
// empty when ss is.
func spanOf(ss []base.Slice) base.Range {
	if len(ss) == 0 {
		return base.Range{Upper: base.UpperAt(nil)}
	}
	sorted := slices.Clone(ss)
	slices.SortFunc(sorted, func(a, b base.Slice) int { return bytes.Compare(a.Range.Lower, b.Range.Lower) })
	r := base.Range{Lower: sorted[0].Range.Lower, Upper: sorted[0].Range.Upper}
	for _, sl := range sorted[1:] {
		last, ok := r.Upper.Key()
		if !ok {
			break
		}
		if u, ok := sl.Range.Upper.Key(); !ok || bytes.Compare(u, last) > 0 {
			r.Upper = sl.Range.Upper
		}
	}
	return r
}

// slicesIn returns the slices of the run r that overlap the range span.
func slicesIn(r *manifest.Run, span base.Range) []base.Slice {
	if r == nil || span.IsEmpty() {
		return nil
	}
	rs := r.Slices()
	i := sort.Search(len(rs), func(i int) bool { return rs[i].Range.Upper.After(span.Lower) })
	j := i
	for j < len(rs) && span.Upper.After(rs[j].Range.Lower) {
		j++
	}
	return rs[i:j]
}

// filesAt returns the data files of the level, or none for a level after 6.
func filesAt(s *manifest.State, level int) []manifest.DataFile {
	if level >= manifest.NumLevels {
		return nil
	}
	var out []manifest.DataFile
	for _, r := range s.Runs(level) {
		out = append(out, r.Files()...)
	}
	return out
}

// cutsIn returns the number of the cuts of a merge into the level whose
// input lies in span: the slices of the level in span that are not of the
// inputs, and the data files of the level after it that overlap span.
func cutsIn(s *manifest.State, level int, span base.Range, inputs map[base.FileName]bool) int {
	n := len(overlapping(runOf(s, level+1), []base.Slice{{Range: span}}))
	for _, sl := range slicesIn(runOf(s, level), span) {
		if !inputs[sl.File] {
			n++
		}
	}
	return n
}

// StepBytesMax returns the most bytes that a step may write on the levels of
// the current state. It is the largest of these bounds:
//
//   - the merge of level 0: StepBytesWorst, which counts Level0RunsMax runs
//     of a memtable and a batch each, and BaseSize for the base level, with
//     the target of the base level in place of BaseSize when the target is
//     larger, and the cuts of the whole range of the keys;
//   - the push-down of each data file of the levels 1 to 5, with the data
//     files of the next level that it overlaps;
//   - the rewrite of each data file and of each value file;
//
// each with OutputFileOverhead for each file that the step may write, as
// mayWrite counts them. The target of the base level is larger than
// BaseSize when level 6 holds more than BaseSize × LevelMultiplier^5 bytes.
// The threshold of the free space at which the owner refuses writes holds
// this amount, and a flush apart.
func (e *Engine) StepBytesMax() int64 {
	e.mu.Lock()
	cur := e.state
	e.mu.Unlock()
	b := e.boundsOf(cur)
	return max(b.level0, b.pushDown, b.rewrite)
}

// stepBounds are the bounds of StepBytesMax, by the kinds of the steps.
type stepBounds struct {
	level0, pushDown, rewrite int64
}

// boundsOf returns the bounds of the steps on the levels of the state cur,
// as StepBytesMax says.
func (e *Engine) boundsOf(cur *manifest.State) stepBounds {
	t := targetsOf(cur, &e.fixed)
	baseTarget := t.size[t.base]
	if t.base == manifest.NumLevels-1 || thresholdIgnoresTarget {
		baseTarget = 0
	}
	worst := uint64(max(e.fixed.StepBytesWorst, 0))
	baseSize := uint64(max(e.fixed.BaseSize, 0))
	level0 := addSat(worst-min(worst, baseSize), max(baseSize, baseTarget))
	b := stepBounds{level0: e.bound(level0, cutsIn(cur, t.base, base.Range{Upper: base.NoUpper()}, nil))}
	var below map[base.FileName]*input
	for level := manifest.NumLevels - 1; level >= 0; level-- {
		here := map[base.FileName]*input{}
		for i, r := range cur.Runs(level) {
			for _, in := range filesOf(r, func(base.FileName) bool { return true }) {
				here[in.file.Name] = in
				b.rewrite = max(b.rewrite, e.rewriteBound(cur, place{level: level, run: i}, r, in))
				if level == 0 || level == manifest.NumLevels-1 {
					continue
				}
				names := overlapping(runOf(cur, level+1), in.slices)
				size := in.file.Size
				ss := slices.Clone(in.slices)
				for name := range names {
					size += below[name].file.Size
					ss = append(ss, below[name].slices...)
				}
				names[in.file.Name] = true
				b.pushDown = max(b.pushDown, e.bound(size, cutsIn(cur, level+1, spanOf(ss), names)))
			}
		}
		below = here
	}
	for _, f := range cur.ValueFiles() {
		b.rewrite = max(b.rewrite, e.bound(f.Size, 0))
	}
	return b
}

// Plan is what the owner needs to know of the next step to wait between the
// steps.
type Plan struct {
	// Kind is the kind of the next step, or StepNone.
	Kind StepKind
	// Urgent is true when the owner runs the next step with no wait: a
	// frozen memtable waits for its flush, or the row 2 or the row 3 of the
	// order chose the step.
	Urgent bool
	// Rewrite is the earliest time of the engine at which the age of the
	// time of a range deletion of a file reaches RewriteStartAge, so that
	// the row 7 holds for it. It is zero when no file has such a time.
	Rewrite time.Time
}

// Plan returns the plan of the next step. It reads the clock, as the choice
// of a step does.
func (e *Engine) Plan() (Plan, error) {
	e.mu.Lock()
	err := e.usable()
	frozen, cur := e.frozen != nil, e.state
	e.mu.Unlock()
	if err != nil {
		return Plan{}, err
	}
	st := nextStep(cur, frozen, e.tick(), e.floor, &e.fixed)
	p := Plan{Kind: st.kind, Urgent: frozen || st.row == 2 || st.row == 3}
	if at, ok := oldestDeleted(cur, e.floor); ok {
		p.Rewrite = at.Add(e.fixed.RewriteStartAge)
	}
	return p, nil
}

// oldestDeleted returns the oldest time of a range deletion of a data file
// or a value file of s, with a time before floor taken as floor, as the
// order of the steps takes it. ok is false when no file has such a time.
func oldestDeleted(s *manifest.State, floor time.Time) (at time.Time, ok bool) {
	take := func(t time.Time) {
		if t.IsZero() {
			return
		}
		if t.Before(floor) {
			t = floor
		}
		if !ok || t.Before(at) {
			at, ok = t, true
		}
	}
	for level := range manifest.NumLevels {
		for _, f := range filesAt(s, level) {
			take(f.RangeDeleted)
		}
	}
	for _, f := range s.ValueFiles() {
		take(f.RangeDeleted)
	}
	return at, ok
}

// Stats are the numbers of the engine that its owner shows as metrics. The
// numbers of the memtables and of the state are of one moment.
type Stats struct {
	// MemtableBytes is the memory of the active memtable and of the frozen
	// memtable, and RangeDeletions the number of the range deletions of the
	// active memtable.
	MemtableBytes  int64
	RangeDeletions int64
	// Level0Runs is the number of the runs of level 0.
	Level0Runs int
	// MergePendingBytes is the sum, over the levels 1 to 5, of the bytes by
	// which a level is larger than its target.
	MergePendingBytes uint64
	// ExtraSlices is the number of the slices beyond one for each data file.
	ExtraSlices int64
	// ManifestBytes is the size of the manifest of the current state.
	ManifestBytes int
	// PinnedMemory and PinnedDisk are the bytes that snapshots keep out of
	// the current state, as PinnedBytes returns them.
	PinnedMemory, PinnedDisk int64
	// CacheBytes is the memory of the cache of blocks, and OpenFiles the
	// number of the open files.
	CacheBytes int64
	OpenFiles  int
	// DataFiles and ValueFiles are the numbers of the files of the state.
	DataFiles, ValueFiles int
	// DeletedFiles is the number of the data files and the value files of
	// the state that have a time of a range deletion: they wait for their
	// rewrite. DeletedOldest is the oldest such time, with a time before the
	// floor of the open taken as the floor, or zero when there is none.
	DeletedFiles  int
	DeletedOldest time.Time
	// ValueGarbageBytes is the sum, over the value files, of the bytes of
	// their values that no reference refers to, by the estimate of the
	// manifest.
	ValueGarbageBytes uint64
}

// Stats returns the numbers of the engine. It reads no clock and no file.
func (e *Engine) Stats() (Stats, error) {
	e.mu.Lock()
	if err := e.usable(); err != nil {
		e.mu.Unlock()
		return Stats{}, err
	}
	cur := e.state
	st := Stats{MemtableBytes: e.active.m.Size(), RangeDeletions: e.active.m.RangeDeletions()}
	if e.frozen != nil {
		st.MemtableBytes += e.frozen.m.Size()
	}
	e.mu.Unlock()
	st.Level0Runs = len(cur.Runs(0))
	t := targetsOf(cur, &e.fixed)
	for level := 1; level < manifest.NumLevels-1; level++ {
		if size := levelSize(cur, level); size > t.size[level] {
			st.MergePendingBytes += size - t.size[level]
		}
	}
	in := stepInput{state: cur}
	st.ExtraSlices = in.counts().extra
	st.ManifestBytes = e.dir.ManifestBytes()
	st.PinnedMemory, st.PinnedDisk = e.PinnedBytes()
	st.CacheBytes = e.blocks.Bytes()
	st.OpenFiles = e.files.Count()
	for level := range manifest.NumLevels {
		for _, f := range filesAt(cur, level) {
			st.DataFiles++
			if !f.RangeDeleted.IsZero() {
				st.DeletedFiles++
			}
		}
	}
	for _, f := range cur.ValueFiles() {
		st.ValueFiles++
		if !f.RangeDeleted.IsZero() {
			st.DeletedFiles++
		}
		st.ValueGarbageBytes += f.ValueBytes - min(f.ReferencedBytes, f.ValueBytes)
	}
	st.DeletedOldest, _ = oldestDeleted(cur, e.floor)
	return st, nil
}
