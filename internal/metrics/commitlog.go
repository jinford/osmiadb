package metrics

import (
	"fmt"
	"time"
)

// registerCommitLog registers the histograms osmia_commitlog_*.
func (r *Registry) registerCommitLog() error {
	var err error
	if r.commitlogFsync, err = r.reg.RegisterOsmiaCommitlogFsyncDurationSeconds(); err != nil {
		return fmt.Errorf("register osmia_commitlog_fsync_duration_seconds: %w", err)
	}
	if r.commitlogGroup, err = r.reg.RegisterOsmiaCommitlogGroupSize(); err != nil {
		return fmt.Errorf("register osmia_commitlog_group_size: %w", err)
	}
	return nil
}

// CommitLogSynced records the duration d of one physical fsync of the
// CommitLog and the number groupSize of shard entries that the fsync grouped.
func (r *Registry) CommitLogSynced(d time.Duration, groupSize int) {
	if d < 0 {
		d = 0
	}
	r.commitlogFsync.Observe(d.Seconds())
	r.commitlogGroup.Observe(float64(groupSize))
}
