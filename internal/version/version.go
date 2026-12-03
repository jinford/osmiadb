// Package version gives the version of this build, and the level of the
// features that clients can use.
package version

import (
	"runtime"
	"runtime/debug"
	"unicode"
)

// version is the version of a release build. The release build sets it at
// build time with
//
//	-ldflags "-X github.com/osmiadb/osmia/internal/version.version=<version>"
//
// Any other build leaves it empty.
var version string

// unreleased is the version of a build that did not get a version at build
// time.
const unreleased = "0.0"

// String returns the version of this build: the version that the build got
// at build time, or "0.0" when it got none.
func String() string {
	if version == "" {
		return unreleased
	}
	return version
}

// FeatureLevel returns the level of the finalized features. It returns 0,
// because this build has no finalized features.
func FeatureLevel() uint32 { return 0 }

// FormatVersion returns the version of the disk format of this build. The
// disk format is the encoding of the WAL, the snapshot, and the KV. A change
// that only adds fields to the encoding keeps the version, because a build
// without the fields skips them.
func FormatVersion() uint64 { return 1 }

// unknownCommit is the commit of a build that has no information of the
// version control system.
const unknownCommit = "unknown"

// Commit returns the commit from which the binary was built, as the Go
// toolchain records it at build time. It returns "unknown" when the build
// has no record of the commit, as in a build outside a Git repository.
func Commit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return unknownCommit
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && s.Value != "" {
			return s.Value
		}
	}
	return unknownCommit
}

// GoVersion returns the version of Go that built the binary, such as
// "go1.26.1". The version of Go decides the version of the Unicode data.
func GoVersion() string { return runtime.Version() }

// UnicodeVersion returns the version of the Unicode data that the binary
// carries, such as "17.0.0". The functions of SQL that use Unicode data,
// such as lower and upper, use the tables of the package unicode, so the
// version of Go decides it.
func UnicodeVersion() string { return unicode.Version }
