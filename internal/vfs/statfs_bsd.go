//go:build darwin || dragonfly || freebsd

package vfs

import "syscall"

// statfs returns the space of the disk that holds name.
func statfs(name string) (DiskSpace, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(name, &s); err != nil {
		return DiskSpace{}, err
	}
	size := uint64(s.Bsize)
	return DiskSpace{
		Total: uint64(s.Blocks) * size,
		Used:  (uint64(s.Blocks) - uint64(s.Bfree)) * size,
		Avail: uint64(s.Bavail) * size,
	}, nil
}
