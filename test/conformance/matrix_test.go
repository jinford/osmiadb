package conformance

import (
	"slices"
	"strings"
	"testing"
)

// The axes of the matrix. A scenario runs once for each combination of the
// values that it supports. The value of each constant is its name in the
// names of the subtests. The empty value marks an axis that does not apply to
// a scenario.

// entryPoint is the public entry point that a scenario sends requests to.
type entryPoint string

const (
	entryGRPC     entryPoint = "grpc"
	entryHTTPJSON entryPoint = "http-json"
)

// configuration is how the server stores data and how many nodes it has.
type configuration string

const (
	// configInMemory is a single node that runs with --in-memory.
	configInMemory configuration = "in-memory"
	// configSingleNode is a single node that writes to disk.
	configSingleNode configuration = "single-node"
	// configHighAvailability is a cluster of nodes that write to disk.
	configHighAvailability configuration = "high-availability"
)

// sendMode is how a scenario sends a transaction.
type sendMode string

const (
	sendBatch       sendMode = "batch"
	sendInteractive sendMode = "interactive"
)

// The values of each axis, in the order of the subtests.
var (
	entryPoints    = []entryPoint{entryGRPC, entryHTTPJSON}
	configurations = []configuration{configInMemory, configSingleNode, configHighAvailability}
	sendModes      = []sendMode{sendBatch, sendInteractive}
)

// combination is one value on each axis. A field is empty when its axis does
// not apply to the scenario.
type combination struct {
	entryPoint    entryPoint
	configuration configuration
	sendMode      sendMode
}

// name returns the name of the subtest that runs the combination, such as
// "grpc,in-memory,batch". It leaves out the axes that do not apply.
func (c combination) name() string {
	var parts []string
	for _, v := range []string{string(c.entryPoint), string(c.configuration), string(c.sendMode)} {
		if v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, ",")
}

// possible reports whether the combination can run at all. HTTP/JSON has no
// bidirectional streams, so it cannot send an interactive transaction.
func (c combination) possible() bool {
	return c.entryPoint != entryHTTPJSON || c.sendMode != sendInteractive
}

// scenario is the steps of one test, and the values on each axis that the
// steps support. An axis with no values does not apply to the scenario.
type scenario struct {
	entryPoints    []entryPoint
	configurations []configuration
	sendModes      []sendMode
	run            func(t *testing.T, c combination)
}

// combinations returns every possible combination of the values that the
// scenario supports, in the order of the subtests.
func (s scenario) combinations() []combination {
	var cs []combination
	for _, e := range supported(entryPoints, s.entryPoints) {
		for _, cf := range supported(configurations, s.configurations) {
			for _, m := range supported(sendModes, s.sendModes) {
				if c := (combination{e, cf, m}); c.possible() {
					cs = append(cs, c)
				}
			}
		}
	}
	return cs
}

// supported returns the values of all that are in declared, in the order of
// all. When declared is empty, the axis does not apply, and supported returns
// only the empty value.
func supported[V comparable](all, declared []V) []V {
	if len(declared) == 0 {
		var none V
		return []V{none}
	}
	var vs []V
	for _, v := range all {
		if slices.Contains(declared, v) {
			vs = append(vs, v)
		}
	}
	return vs
}

// runScenario runs the scenario once for each of its combinations, each in a
// parallel subtest with the name of the combination. It does not run, and
// does not report, the combinations that the scenario does not support. When
// no axis applies, it runs the scenario once in t. It fails t when the
// scenario has no combination to run. It also fails t when two combinations
// that differ only in the entry point give different outcomes.
//
// The subtests start after the function of t returns, so that function
// checks nothing after runScenario. The combinations run at the same time,
// so they share no server and no other state.
func runScenario(t *testing.T, s scenario) {
	t.Helper()
	cs := s.combinations()
	if len(cs) == 0 {
		t.Fatal("the scenario supports no combination that can run")
	}
	ec := compareEntryPoints(t)
	for _, c := range cs {
		if c.name() == "" {
			s.run(t, c)
			continue
		}
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			ec.track(t, c)
			s.run(t, c)
		})
	}
}
