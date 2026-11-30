package server

import (
	"context"
	"time"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// faultStallLimit is the clock fault that makes the limit of a write or a
// sync on the disk pass at once.
const faultStallLimit = "disk_stall"

// stallLimit returns how long a write or a sync on the disk may take.
func stallLimit() time.Duration {
	if testport.Enabled && testport.Fault(testport.Clock, faultStallLimit) {
		return 0
	}
	return vfs.StallLimit
}

// disk returns the disk of the operating system, in a Watch. A write or a
// sync on it that does not return within its limit stops the process
// through h. The call has no caller that could get the error.
func disk(h *halt.Halter) *vfs.Watch {
	return vfs.NewWatch(faultDisk(vfs.OS{}), stallLimit(), clock.Real{}.Now, func(err error) {
		_ = h.Stop(context.Background(), err)
	})
}
