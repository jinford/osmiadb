// Package version gives the version of this build, and the level of the
// features that clients can use.
package version

// String returns the version of this build. It returns "", because this
// build does not record a version.
func String() string { return "" }

// FeatureLevel returns the level of the finalized features. It returns 0,
// because this build has no finalized features.
func FeatureLevel() uint32 { return 0 }
