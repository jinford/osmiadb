package base

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/storagefixed"
)

func TestTheReleaseBuildHasTheFixedValuesOfTheList(t *testing.T) {
	f := LoadFixed(NoMemoryLimit)
	if f.MemtableSize != storagefixed.MemtableSize || f.BaseSize != storagefixed.BaseSize ||
		f.BlockCacheSize != storagefixed.BlockCacheSizeWithoutMemoryLimit || f.StepBytesWorst != storagefixed.StepBytesWorst ||
		f.RewriteUrgentAge != storagefixed.RewriteUrgentAge || f.OpenFilesMax != storagefixed.OpenFilesMax {
		t.Errorf("LoadFixed = %+v, want the values of the list", f)
	}
}

func TestTheBlockCacheIsAQuarterOfTheMemoryLimit(t *testing.T) {
	if got := LoadFixed(4 << 30).BlockCacheSize; got != 1<<30 {
		t.Errorf("the block cache with a memory limit of 4 GiB is %d bytes, want 1 GiB", got)
	}
}

// txWriteMax is the limit of the writes of one transaction. A memtable of
// entries holds at most a memtable and one such batch.
const txWriteMax = 64 << 20

func TestTheWorstStepIsTheLimitOfTheInputOfAMergeOfLevel0(t *testing.T) {
	want := storagefixed.Level0RunsMax*(storagefixed.MemtableSize+txWriteMax) + storagefixed.BaseSize
	if storagefixed.StepBytesWorst != want {
		t.Errorf("the worst case of the bytes of a step is %d, want %d", storagefixed.StepBytesWorst, want)
	}
	if storagefixed.BaseSize != 4*storagefixed.MemtableSize {
		t.Errorf("the base size is %d, want four memtables", storagefixed.BaseSize)
	}
}
