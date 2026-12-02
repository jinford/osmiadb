//go:build osmiatest

package engine

// SetDropDeleteMarks turns on or off the deliberate defect that makes the
// flush drop every delete mark.
func SetDropDeleteMarks(on bool) { dropDeleteMarks = on }

// MergeCounts are the counts and the sizes of one merge or push-down.
type MergeCounts struct {
	Kind                             string
	From, To                         int
	ReadFrom, ReadTo, Moved, Written uint64
	MovedFiles, NewFiles             int
	LargestTo, BaseTarget            uint64
	ItemsRead, ItemsWritten          uint64
	Shadowed, MarksDropped           uint64
	CutSize, CutOverlap, CutGap      int
}

// SetOnStep sets the function that gets the counts of each merge and
// push-down, or none when fn is nil.
func SetOnStep(fn func(MergeCounts)) {
	if fn == nil {
		onStep = nil
		return
	}
	onStep = func(s mergeStats) {
		fn(MergeCounts{
			Kind: s.kind.String(), From: s.from, To: s.to,
			ReadFrom: s.readFrom, ReadTo: s.readTo, Moved: s.moved, Written: s.written,
			MovedFiles: s.movedFiles, NewFiles: s.newFiles,
			LargestTo: s.largestTo, BaseTarget: s.baseTarget,
			ItemsRead: s.itemsRead, ItemsWritten: s.itemsWritten,
			Shadowed: s.shadowed, MarksDropped: s.marksDropped,
			CutSize: s.cuts[cutSize], CutOverlap: s.cuts[cutOverlap], CutGap: s.cuts[cutGap],
		})
	}
}

// SetMoveIgnoresOverlap turns on or off the deliberate defect that moves a
// data file whatever it overlaps in the level after the destination.
func SetMoveIgnoresOverlap(on bool) { moveIgnoresOverlap = on }

// SetDropMergeMarks turns on or off the deliberate defect that makes a merge
// drop each delete mark.
func SetDropMergeMarks(on bool) { dropMergeMarks = on }

// SetLevel0AsLevel turns on or off the deliberate defect that takes the
// places older than a run of level 0 for those of a level.
func SetLevel0AsLevel(on bool) { level0AsLevel = on }

// RewriteCounts are the counts of one rewrite.
type RewriteCounts struct {
	// Row is the row of the order of the steps that chose the rewrite, and
	// Level the level of the data file.
	Row, Level                            int
	Read, Written                         uint64
	NewFiles                              int
	ItemsRead, ItemsWritten, MarksDropped uint64
	CutSize, CutOverlap, CutGap           int
}

// SetOnRewrite sets the function that gets the counts of each rewrite, or
// none when fn is nil.
func SetOnRewrite(fn func(RewriteCounts)) {
	if fn == nil {
		onRewrite = nil
		return
	}
	onRewrite = func(s rewriteStats) {
		fn(RewriteCounts{
			Row: s.row, Level: s.at.level,
			Read: s.read, Written: s.written, NewFiles: s.newFiles,
			ItemsRead: s.itemsRead, ItemsWritten: s.itemsWritten, MarksDropped: s.marksDropped,
			CutSize: s.cuts[cutSize], CutOverlap: s.cuts[cutOverlap], CutGap: s.cuts[cutGap],
		})
	}
}

// SetRewriteAsLevel turns on or off the deliberate defect that takes the
// places older than a run of level 0, for its rewrite, for those of a level.
func SetRewriteAsLevel(on bool) { rewriteAsLevel = on }

// SetKeepPositions turns on or off the deliberate defect that makes the
// flush keep a merge position that its range deletions hold.
func SetKeepPositions(on bool) { keepPositions = on }

// SetKeepDeletedSlices turns on or off the deliberate defect that makes the
// flush apply no range deletion to the slices.
func SetKeepDeletedSlices(on bool) { keepDeletedSlices = on }

// SetWalkIgnoresRanges turns on or off the deliberate defect that makes a
// walk give the keys that a range deletion of a newer memtable holds.
func SetWalkIgnoresRanges(on bool) { walkIgnoresRanges = on }
