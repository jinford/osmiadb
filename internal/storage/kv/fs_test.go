package kv

import (
	"errors"
	"testing"

	pvfs "github.com/cockroachdb/pebble/v2/vfs"

	"github.com/jinford/osmiadb/internal/vfs"
)

// noStatfs is a disk that cannot read its space, as on an operating system
// where the package vfs does not read it.
type noStatfs struct{ *vfs.Mem }

func (noStatfs) Statfs(string) (vfs.DiskSpace, error) { return vfs.DiskSpace{}, errors.ErrUnsupported }

// TestGetDiskUsageTellsPebbleWhenTheDiskCannotReadItsSpace checks that Pebble
// gets its own error for an operation that is not supported, so that it does
// without the space and does not break the store.
func TestGetDiskUsageTellsPebbleWhenTheDiskCannotReadItsSpace(t *testing.T) {
	_, err := pebbleFS{fs: noStatfs{vfs.NewMem()}}.GetDiskUsage("/")
	if !errors.Is(err, pvfs.ErrUnsupported) {
		t.Errorf("GetDiskUsage returned %v, want %v", err, pvfs.ErrUnsupported)
	}
}
