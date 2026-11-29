package conformance

import (
	"maps"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/jinford/osmiadb/api/go/osmia/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

// The tests in this file are scale checks of the log. They change the number
// of requests or the length of time, and count the log lines at the level
// info or higher.

// scaleRequests is the number of rounds of requests of the smaller run of a
// scale check. The larger run sends scaleFactor times as many.
const scaleRequests = 20

// scaleFactor is how many times more requests the larger run sends.
const scaleFactor = 10

// logLineMargin is the margin of error of the count of the log lines at info
// or higher. The server writes these lines when its state changes, not when
// time passes, so the count does not depend on timing, and the margin is 0.
const logLineMargin = 0

// infoLevels are the levels of the log lines that the scale checks count.
var infoLevels = map[any]bool{"info": true, "warn": true, "error": true}

func TestScaleLogLinesDoNotGrowWithRequests(t *testing.T) {
	runScenario(t, scenario{
		entryPoints: entryPoints,
		run: func(t *testing.T, c combination) {
			small := eventCounts(t, logLinesAfterRequests(t, c, scaleRequests))
			large := eventCounts(t, logLinesAfterRequests(t, c, scaleRequests*scaleFactor))
			if total(large) > total(small)+logLineMargin {
				t.Errorf("%d rounds of requests gave %d log lines at info or higher, and %d rounds gave %d, want at most %d more: %v and %v",
					scaleRequests, total(small), scaleRequests*scaleFactor, total(large), logLineMargin, small, large)
			}
			for event, n := range large {
				if n > small[event]+logLineMargin {
					t.Errorf("event %s: %d rounds of requests gave %d lines, and %d rounds gave %d, want at most %d more",
						event, scaleRequests, small[event], scaleRequests*scaleFactor, n, logLineMargin)
				}
			}
			// The server stays in memory for the whole run, so the line of
			// that state comes once, and does not repeat under load.
			if large["in_memory_mode"] != 1 {
				t.Errorf("%d rounds of requests gave %d lines of in_memory_mode, want 1", scaleRequests*scaleFactor, large["in_memory_mode"])
			} else {
				t.Logf("covers %s %s", "event", "in_memory_mode")
			}
		},
	})
}

// logLinesAfterRequests starts a server, sends it n rounds of requests
// through the entry point of c, stops it, and returns all its log lines. Each
// round has a request that the server can answer and a request that it must
// reject, so that the check covers both paths.
func logLinesAfterRequests(t *testing.T, c combination, n int) []outputLine {
	t.Helper()
	s := startServer(t)
	cl := newClient(t, s, c.entryPoint)
	for range n {
		if got := cl.getServerInfo(t); got.code != 0 && got.code != connect.CodeUnimplemented {
			t.Fatalf("GetServerInfo = %+v, want a response or UNIMPLEMENTED", got)
		}
		res, err := cl.test.AdvanceClock(t.Context(), &osmiav1.AdvanceClockRequest{Delta: durationpb.New(-time.Second)})
		if got := record(t, "AdvanceClock", res, err); got.code == 0 {
			t.Fatalf("AdvanceClock with a negative delta = %+v, want an error", got)
		}
	}
	if code := s.stop(t); code != 0 {
		t.Fatalf("osmia exited with %d after SIGTERM, want 0", code)
	}
	return s.p.logLines()
}

// eventCounts returns the number of the log lines at info or higher for each
// event. It fails the test when such a line has no event.
func eventCounts(t *testing.T, lines []outputLine) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, l := range lines {
		if !infoLevels[l.fields["level"]] {
			continue
		}
		event, ok := l.fields["event"].(string)
		if !ok {
			t.Fatalf("a log line at %v has no event: %s", l.fields["level"], l.text)
		}
		counts[event]++
	}
	return counts
}

// total returns the sum of the counts.
func total(counts map[string]int) int {
	n := 0
	for v := range maps.Values(counts) {
		n += v
	}
	return n
}

// idleHours is how long, in hours of the virtual clock, the idle check lets
// the server stay idle.
const idleHours = 72

func TestScaleIdleServerDoesNotRepeatLogLines(t *testing.T) {
	s := startServer(t)
	cl := newClient(t, s, entryGRPC)
	for range idleHours {
		res, err := cl.test.AdvanceClock(t.Context(), &osmiav1.AdvanceClockRequest{Delta: durationpb.New(time.Hour)})
		got := record(t, "AdvanceClock", res, err)
		if got.code == connect.CodeUnimplemented {
			t.Skipf("AdvanceClock = %+v; the server does not serve the virtual clock", got)
		}
		if got.code != 0 {
			t.Fatalf("AdvanceClock by 1h = %+v, want a response", got)
		}
	}
	if code := s.stop(t); code != 0 {
		t.Fatalf("osmia exited with %d after SIGTERM, want 0", code)
	}
	for event, n := range eventCounts(t, s.p.logLines()) {
		if n != 1 {
			t.Errorf("event %s: %d lines over %d idle hours of the virtual clock, want 1", event, n, idleHours)
		}
	}
}
