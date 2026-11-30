//go:build osmiatest

package server

import (
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// faultStall is the disk fault that makes each sync on the disk block for
// ever, as on a disk that stalls.
const faultStall = "stall"

// faultDisk returns fsys in a Fault that applies the disk faults of the
// test-only build.
func faultDisk(fsys vfs.FS) vfs.FS {
	return vfs.NewFault(fsys, func(class vfs.Class, _ string) error {
		if class == vfs.ClassSync && testport.Fault(testport.Disk, faultStall) {
			select {}
		}
		return nil
	})
}
