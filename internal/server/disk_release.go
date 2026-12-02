//go:build !osmiatest

package server

import "github.com/osmiadb/osmia/internal/environment/vfs"

// faultDisk returns fsys. The release build has no fault.
func faultDisk(fsys vfs.FS) vfs.FS { return fsys }
