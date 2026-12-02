//go:build !osmiatest

package harness

import (
	"context"
	"errors"

	"github.com/osmiadb/osmia/internal/environment/vfs"
)

// diskFaultsBuilt says whether this build can inject the faults of the disk.
// Only the test-only build has the disk that injects them.
const diskFaultsBuilt = false

// faultDisk returns disk. It fails when faults has a fault, because this
// build cannot inject it.
func faultDisk(disk vfs.FS, faults []DiskFault, _ func(), _ func(string)) (vfs.FS, error) {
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

// runServerCrashPoints fails, because the crash points need the disk of the
// test-only build that records each write and each sync.
func runServerCrashPoints(context.Context, string, Seed, int, []string) (*Result, int, error) {
	return nil, 0, errors.New("the crash points need the test-only build; run the tests with -tags osmiatest")
}

// recordingDisk fails, because the disk that records each write and each
// sync is in the test-only build.
func recordingDisk(string, string) (vfs.FS, func() error, error) {
	return nil, nil, errors.New("the recording of the disk of a server needs the test-only build; run the tests with -tags osmiatest")
}

// watchSteps does nothing in the release build, whose storage engine tells
// no step.
func watchSteps(<-chan struct{}) {}
