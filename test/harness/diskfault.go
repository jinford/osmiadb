//go:build !osmiatest

package harness

import (
	"context"
	"errors"

	"github.com/jinford/osmiadb/internal/vfs"
)

// diskFaultsBuilt says whether this build can inject the faults of the disk.
// Only the test-only build has the disk that injects them.
const diskFaultsBuilt = false

// faultDisk returns disk. It fails when faults has a fault, because this
// build cannot inject it.
func faultDisk(disk vfs.FS, faults []DiskFault) (vfs.FS, error) {
	if len(faults) > 0 {
		return nil, errors.New("the faults of the disk need the test-only build; run the tests with -tags osmiatest")
	}
	return disk, nil
}

// runCrashPoints fails, because the crash points need the disk of the
// test-only build that records each write and each sync.
func runCrashPoints(context.Context, string, Seed, int) (*Result, int, error) {
	return nil, 0, errors.New("the crash points need the test-only build; run the tests with -tags osmiatest")
}
