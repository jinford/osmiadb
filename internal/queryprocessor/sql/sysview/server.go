package sysview

import (
	"math"

	"github.com/osmiadb/osmia/internal/gen/defs/systemviews"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/tzdata"
	"github.com/osmiadb/osmia/internal/version"
)

// readServer reads system.server: one row, with the versions of the build
// and the state of the server of c.
//
// The server writes the disk format of its build, and has no older format
// to go back to: finalized is TRUE, and min_downgrade_version is the version
// of the build. The server refuses no write for the free space of its disk:
// disk_write_stop_bytes is 0, and disk_space_low is FALSE. It sends no
// backup: backup_pending_wal_bytes is 0, and backup_lag is NULL. A server in
// memory keeps no data on a disk, and has 0 for disk_free_bytes.
func readServer(c *Context, yield func(row systemviews.ServerRow[types.Value]) error) error {
	var free uint64
	if c.Server.DiskFree != nil {
		var err error
		if free, err = c.Server.DiskFree(); err != nil {
			return err
		}
	}
	limit := types.Null()
	if l := c.Server.MemoryLimit; l > 0 && l < math.MaxInt64 {
		limit = types.Uint64Value(uint64(l))
	}
	return yield(systemviews.ServerRow[types.Value]{
		Version:               types.StringValue(version.String()),
		FormatVersion:         types.Uint64Value(version.FormatVersion()),
		FeatureLevel:          types.Uint64Value(uint64(version.FeatureLevel())),
		Finalized:             types.BoolValue(true),
		MinDowngradeVersion:   types.StringValue(version.String()),
		TzdataVersion:         types.StringValue(tzdata.Version()),
		UnicodeVersion:        types.StringValue(version.UnicodeVersion()),
		DiskFreeBytes:         types.Uint64Value(free),
		DiskWriteStopBytes:    types.Uint64Value(0),
		DiskSpaceLow:          types.BoolValue(false),
		BackupPendingWalBytes: types.Uint64Value(0),
		BackupLag:             types.Null(),
		InMemory:              types.BoolValue(c.Server.InMemory),
		MemoryLimitBytes:      limit,
	})
}
