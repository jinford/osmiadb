//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package vfs

import (
	"errors"
	"os"
)

// flock fails, because this operating system has no flock(2).
func flock(*os.File) error { return errors.ErrUnsupported }
