//go:build !race

package conformance

// raceDetector says that the test binary has the race detector. The tests
// then build osmia with the race detector too.
const raceDetector = false
