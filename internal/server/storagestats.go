package server

import (
	"github.com/osmiadb/osmia/internal/metrics"
	"github.com/osmiadb/osmia/internal/storage/kv"
)

// storageStats returns the function that reads the numbers of the metrics of
// the storage engine of the Table / State layer from tables.
func storageStats(tables *kv.EngineStore) func() (metrics.Storage, error) {
	return func() (metrics.Storage, error) {
		st, err := tables.Stats()
		if err != nil {
			return metrics.Storage{}, err
		}
		steps := make([]metrics.StepBytes, len(st.StepBytes))
		for i, b := range st.StepBytes {
			steps[i] = metrics.StepBytes{Kind: kv.StepKindNames[i], Bytes: b}
		}
		return metrics.Storage{
			WriteBufferBytes: st.WriteBufferBytes, WriteBufferRangeDeletions: st.WriteBufferRangeDeletions,
			WriteStall: st.WriteStall, Level0Runs: st.Level0Runs, MergePendingBytes: st.MergePendingBytes,
			ExtraSlices: st.ExtraSlices, ManifestBytes: st.ManifestBytes, StepBytes: steps,
			PinnedMemoryBytes: st.PinnedMemoryBytes, PinnedDiskBytes: st.PinnedDiskBytes,
			CacheBytes: st.CacheBytes, OpenFiles: st.OpenFiles,
			DeletedDataFiles: st.DeletedDataFiles, DeletedDataOldestAge: st.DeletedDataOldestAge,
			ValueGarbageBytes: st.ValueGarbageBytes, DataFiles: st.DataFiles, ValueFiles: st.ValueFiles,
		}, nil
	}
}
