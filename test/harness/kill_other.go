//go:build !unix

package harness

import "errors"

// sigkill fails, because only a Unix system has SIGKILL.
func sigkill() error { return errors.New("SIGKILL needs a Unix system") }
