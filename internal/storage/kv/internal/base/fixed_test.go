package base

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/storagefixed"
)

func TestTheReleaseBuildHasTheFixedValuesOfTheList(t *testing.T) {
	f := LoadFixed(NoMemoryLimit)
	if f.MemtableSize != storagefixed.MemtableSize || f.BaseSize != storagefixed.BaseSize ||
		f.BlockCacheSize != storagefixed.BlockCacheSizeWithoutMemoryLimit ||
		f.RewriteUrgentAge != storagefixed.RewriteUrgentAge || f.OpenFilesMax != storagefixed.OpenFilesMax {
		t.Errorf("LoadFixed = %+v, want the values of the list", f)
	}
	if f.BaseSize != 4*f.MemtableSize {
		t.Errorf("the base size is %d, want four memtables of %d", f.BaseSize, f.MemtableSize)
	}
}

func TestTheBlockCacheIsAQuarterOfTheMemoryLimit(t *testing.T) {
	if got := LoadFixed(4 << 30).BlockCacheSize; got != 1<<30 {
		t.Errorf("the block cache with a memory limit of 4 GiB is %d bytes, want 1 GiB", got)
	}
}
