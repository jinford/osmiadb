package vfs

import "syscall"

// statfs returns the space of the disk that holds name. On Linux, the counts
// of blocks are in units of Frsize.
func statfs(name string) (DiskSpace, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(name, &s); err != nil {
		return DiskSpace{}, err
	}
	size := uint64(s.Frsize)
	return DiskSpace{
		Total: s.Blocks * size,
		Used:  (s.Blocks - s.Bfree) * size,
		Avail: s.Bavail * size,
	}, nil
}
