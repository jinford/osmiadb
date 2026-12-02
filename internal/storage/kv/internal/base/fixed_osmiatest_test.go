//go:build osmiatest

package base

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/storagefixed"
	"github.com/osmiadb/osmia/internal/testport"
)

func TestTheSmallThresholdsKeepTheRatiosOfTheValues(t *testing.T) {
	testport.SetSmallThresholds(true)
	t.Cleanup(func() { testport.SetSmallThresholds(false) })
	f := LoadFixed(NoMemoryLimit)
	if f.MemtableSize >= storagefixed.MemtableSize || f.BlockCacheSize >= storagefixed.BlockCacheSizeWithoutMemoryLimit {
		t.Fatalf("LoadFixed = %+v, want small values", f)
	}
	if f.BaseSize != 4*f.MemtableSize {
		t.Errorf("the small base size is %d, want four memtables of %d", f.BaseSize, f.MemtableSize)
	}
	if f.ValueSplitMin != f.MemtableSize/2 {
		t.Errorf("the small least amount to split is %d, want half a memtable of %d", f.ValueSplitMin, f.MemtableSize)
	}
	if f.OverlapMax != 10*f.DataFileSizeTarget {
		t.Errorf("the small limit of the overlap is %d, want ten data files of %d", f.OverlapMax, f.DataFileSizeTarget)
	}
	if f.DataBlockSizeTarget >= f.DataFileSizeTarget || f.LargeValueThreshold >= f.ValueSplitMin || f.ValueChunkSize >= f.ValueFileSizeTarget {
		t.Errorf("the small values %+v do not keep their order", f)
	}
	if f.StepBytesWorst != storagefixed.StepBytesWorst {
		t.Errorf("the small worst case of the bytes of a step is %d, want %d", f.StepBytesWorst, storagefixed.StepBytesWorst)
	}
	testport.SetSmallThresholds(false)
	if got := LoadFixed(NoMemoryLimit); got.MemtableSize != storagefixed.MemtableSize {
		t.Errorf("LoadFixed after the small thresholds went off = %+v", got)
	}
}
