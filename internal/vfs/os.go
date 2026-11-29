package vfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// The modes of new files and directories. Only the owner of the process can
// read and change the data.
const (
	fileMode fs.FileMode = 0o600
	dirMode  fs.FileMode = 0o700
)

// OS is the disk of the operating system. Its methods call the os package.
type OS struct{}

// Create makes a new empty file at name, and opens it for reading and
// writing.
func (OS) Create(name string) (File, error) {
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Open opens the file at name for reading.
func (OS) Open(name string) (File, error) {
	f, err := openKind(name, false)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// OpenReadWrite opens the file at name for reading and writing.
func (OS) OpenReadWrite(name string) (File, error) {
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// OpenDir opens the directory at name.
func (OS) OpenDir(name string) (Dir, error) {
	f, err := openKind(name, true)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// openKind opens name for reading. It fails when name is a directory and dir
// is false, or when name is a file and dir is true.
func openKind(name string, dir bool) (*os.File, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	switch {
	case err != nil:
	case dir && !info.IsDir():
		err = pathError("open", name, syscall.ENOTDIR)
	case !dir && info.IsDir():
		err = pathError("open", name, syscall.EISDIR)
	default:
		return f, nil
	}
	if cerr := f.Close(); cerr != nil {
		err = errors.Join(err, cerr)
	}
	return nil, err
}

// Mkdir makes a new empty directory at name.
func (OS) Mkdir(name string) error { return os.Mkdir(name, dirMode) }

// Remove removes the file or the empty directory at name.
func (OS) Remove(name string) error { return os.Remove(name) }

// Rename moves the file or the directory at oldname to newname.
func (OS) Rename(oldname, newname string) error { return os.Rename(oldname, newname) }

// Link makes newname a second name of the file at oldname.
func (OS) Link(oldname, newname string) error { return os.Link(oldname, newname) }

// List returns the names in the directory at name, sorted.
func (OS) List(name string) ([]string, error) {
	entries, err := os.ReadDir(name)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, nil
}

// Stat describes the file or the directory at name.
func (OS) Stat(name string) (fs.FileInfo, error) { return os.Stat(name) }

// Lock takes an exclusive lock on the file at name. The lock is flock(2) on
// the open file, so a second Lock on the same file fails, also in the same
// process.
func (OS) Lock(name string) (io.Closer, error) {
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, fileMode)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		err = pathError("lock", name, err)
		if cerr := f.Close(); cerr != nil {
			err = errors.Join(err, cerr)
		}
		return nil, err
	}
	return f, nil
}

// Statfs returns the space of the disk that holds name.
func (OS) Statfs(name string) (DiskSpace, error) {
	s, err := statfs(name)
	if err != nil {
		return DiskSpace{}, pathError("statfs", name, err)
	}
	return s, nil
}
