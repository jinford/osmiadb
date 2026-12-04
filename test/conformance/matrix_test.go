package conformance

import (
	"fmt"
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

// sendMode is how the client of a scenario sends each transaction that the
// scenario gives it: as one ExecuteTx, or as one stream of Transaction with
// BeginTx, one SqlStep for each statement, and CommitTx. The client gives the
// scenario the same result shape in both modes.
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
	entryPoints         []entryPoint
	configurations      []configuration
	configurationReason string
	// sends is the send modes of the transactions of the scenario. Its zero
	// value says that the scenario sends no transaction: its client then
	// fails the test when the scenario sends one.
	sends sends
	// large says that the scenario sends, receives, or makes the server
	// hold values near a limit of a size. Each of its combinations holds a
	// place among the tests of large values while it runs, and with the
	// race detector only one of its combinations runs: see
	// holdLargeValues and raceCombination.
	large bool
	run   func(t *testing.T, c combination)
}

// sends is the send modes that a scenario runs in, and the reason when it
// does not run in each of them.
type sends struct {
	modes  []sendMode
	reason string
}

// eachSendMode is the declaration of a scenario that sends transactions,
// and runs in each send mode.
var eachSendMode = sends{modes: sendModes}

// batchOnly is the declaration of a scenario that sends transactions, and
// runs only in the batch mode, for reason. The runner reports each
// combination in the interactive mode as skipped, with the reason.
func batchOnly(reason string) sends {
	return sends{modes: []sendMode{sendBatch}, reason: reason}
}

// combinations returns every possible combination of the values that the
// scenario supports, in the order of the subtests.
func (s scenario) combinations() []combination {
	return possible(s.entryPoints, s.configurations, s.sends.modes)
}

// excluded returns every possible combination in a send mode that the
// scenario does not run in, in the order of the subtests. It returns none
// when the scenario sends no transaction.
func (s scenario) excluded() []combination {
	if len(s.sends.modes) == 0 {
		return nil
	}
	var cs []combination
	for _, c := range possible(s.entryPoints, s.configurations, sendModes) {
		if !slices.Contains(s.sends.modes, c.sendMode) {
			cs = append(cs, c)
		}
	}
	return cs
}

// possible returns every possible combination of the values es, cfs, and
// ms, in the order of the subtests.
func possible(es []entryPoint, cfs []configuration, ms []sendMode) []combination {
	var cs []combination
	for _, e := range supported(entryPoints, es) {
		for _, cf := range supported(configurations, cfs) {
			for _, m := range supported(sendModes, ms) {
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
// does not report, the combinations that the scenario does not support,
// except a send mode that the scenario names a reason for: it reports each
// such combination as a subtest that it skips with the reason. When no axis
// applies, it runs the scenario once in t. It fails t when the scenario has
// no combination to run, or runs in one send mode with no reason. It also
// fails t when two combinations that differ only in the entry point or the
// send mode give different outcomes.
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
	if slices.Contains(s.configurations, configInMemory) != slices.Contains(s.configurations, configSingleNode) && s.configurationReason == "" {
		t.Fatalf("the scenario runs in the configurations %v and not in both %s and %s, and names no reason", s.configurations, configInMemory, configSingleNode)
	}
	if !slices.Equal(s.sends.modes, sendModes) && len(s.sends.modes) > 0 && s.sends.reason == "" {
		t.Fatalf("the scenario runs in the send modes %v and not in each of %v, and names no reason", s.sends.modes, sendModes)
	}
	cc := compareCombinations(t)
	run := s.run
	if s.large {
		only := raceCombination(cs)
		run = func(t *testing.T, c combination) {
			if raceDetector && c != only {
				t.Skip("with the race detector, a scenario of large values runs only in " + only.name())
			}
			holdLargeValues(t)
			s.run(t, c)
		}
	}
	for _, c := range cs {
		if c.name() == "" {
			clientModes.set(t, c.sendMode)
			run(t, c)
			continue
		}
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			clientModes.set(t, c.sendMode)
			cc.track(t, c)
			run(t, c)
		})
	}
	for _, c := range s.excluded() {
		t.Run(c.name(), func(t *testing.T) {
			t.Skip("the scenario runs only in the send modes " + fmt.Sprint(s.sends.modes) + ": " + s.sends.reason)
		})
	}
}
