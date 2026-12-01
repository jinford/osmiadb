package conformance

import (
	"fmt"
	"testing"
)

// deletedRangesLimit is the largest number of the deleted ranges that wait
// for their compaction.
const deletedRangesLimit = 1024

// deletedRangesLimitName is the name of the limit of the deleted ranges
// that wait for their compaction.
const deletedRangesLimitName = "コンパクションを待つ、消した範囲"

// gaugeTables is the number of the tables that the test of the gauge creates.
// Their drops delete more ranges than the limit.
const gaugeTables = 300

// deletedRangesWaiting returns the value of osmia_deleted_ranges_waiting of
// the server s.
func deletedRangesWaiting(t *testing.T, s *osmiaServer) float64 {
	t.Helper()
	family, ok := endpointsScrape(t, s)["osmia_deleted_ranges_waiting"]
	if !ok || len(family.GetMetric()) != 1 {
		t.Fatalf("/metrics has no single series of osmia_deleted_ranges_waiting: %v", family)
	}
	return family.GetMetric()[0].GetGauge().GetValue()
}

// A batch waits at the hold point with its snapshot, while other batches
// drop tables. The ranges of each drop wait for the compaction, and the
// gauge osmia_deleted_ranges_waiting counts them, up to the limit. Past the
// limit, a drop still commits, and the gauge stays at the limit. When the
// batch ends, the ranges get their compaction, and the gauge is 0.
func TestTheGaugeCountsTheDeletedRangesThatWaitUpToTheLimit(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    []entryPoint{entryGRPC},
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s, control := startControlledIn(t, c.configuration)
			// The cleanups run in the reverse order of their registration, so
			// the hold ends before the stop of the server, which waits for
			// the end of the compactions.
			t.Cleanup(func() { control(`{"op":"fault","kind":"disk","name":"` + faultReclaimHold + `","on":false}`) })
			cl := newClient(t, s, c.entryPoint)
			cl.batch(t, sqlStep("CREATE TABLE held (id INT64, PRIMARY KEY (id))"))
			for i := 0; i < gaugeTables; i += 20 {
				var creates []string
				for j := i; j < i+20; j++ {
					creates = append(creates, fmt.Sprintf("CREATE TABLE g%d (id INT64, PRIMARY KEY (id))", j))
				}
				cl.batch(t, sqlSteps(creates...)...)
			}
			if n := deletedRangesWaiting(t, s); n != 0 {
				t.Fatalf("before the drops, osmia_deleted_ranges_waiting = %v, want 0", n)
			}

			got, _ := heldBatch(t, cl, control, sqlBatch("SELECT * FROM held"), func() {
				cl.batch(t, sqlStep("DROP TABLE g0"))
				perDrop := int(deletedRangesWaiting(t, s))
				if perDrop < 1 || deletedRangesLimit/perDrop >= gaugeTables {
					t.Fatalf("after one drop, osmia_deleted_ranges_waiting = %d, want a number of ranges whose limit %d is reached by fewer than %d drops", perDrop, deletedRangesLimit, gaugeTables)
				}
				atLimit := deletedRangesLimit / perDrop
				for i := 1; i < atLimit; i++ {
					cl.batch(t, sqlStep(fmt.Sprintf("DROP TABLE g%d", i)))
				}
				if n := deletedRangesWaiting(t, s); n != float64(atLimit*perDrop) {
					t.Errorf("after %d drops of %d ranges, osmia_deleted_ranges_waiting = %v, want %d", atLimit, perDrop, n, atLimit*perDrop)
				}
				t.Logf("covers limit/at " + deletedRangesLimitName)
				for i := atLimit; i < gaugeTables; i++ {
					cl.batch(t, sqlStep(fmt.Sprintf("DROP TABLE g%d", i)))
				}
				if n := deletedRangesWaiting(t, s); n != deletedRangesLimit {
					t.Errorf("after %d drops of %d ranges, past the limit, osmia_deleted_ranges_waiting = %v, want the limit %d", gaugeTables, perDrop, n, deletedRangesLimit)
				}
				// Past the limit, each drop commits, and its ranges join the
				// last range that waits.
				t.Logf("covers limit/over " + deletedRangesLimitName)
				// The hold follows the compaction of every range that waits,
				// which begins when the held batch ends.
				control(`{"op":"fault","kind":"disk","name":"` + faultReclaimHold + `","on":true}`)
			})
			if got.code != 0 {
				t.Fatalf("the held batch = %v, want its results", got)
			}
			control(`{"op":"stalled","kind":"disk","name":"` + faultReclaimHold + `"}`)
			if n := deletedRangesWaiting(t, s); n != 0 {
				t.Errorf("after the held batch ended and the compactions ran, osmia_deleted_ranges_waiting = %v, want 0", n)
			}
			control(`{"op":"fault","kind":"disk","name":"` + faultReclaimHold + `","on":false}`)
			t.Logf("covers metric osmia_deleted_ranges_waiting")
		},
	})
}
