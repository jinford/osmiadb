package metrics

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/metrics"
)

// A metric whose value cannot be read makes /metrics answer 500, so a scrape
// never shows a value that the server did not read.
func TestMetricThatCannotBeReadAnswers500(t *testing.T) {
	reg := metrics.NewRegistry()
	if err := reg.RegisterProcessOpenFdsFunc(func() (float64, error) { return 0, errors.New("read /proc/self/fd: permission denied") }); err != nil {
		t.Fatalf("register process_open_fds: %v", err)
	}
	rec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("GET /metrics with a metric that cannot be read = %d, want 500", rec.Code)
	}
}

// TestTheGaugeOfDeletedRangesReadsTheStorage reads the gauge of the deleted
// ranges that wait for their compaction. Before the server watches the
// storage, the gauge is 0. After it, the gauge gives the number that the
// storage gives at each scrape.
func TestTheGaugeOfDeletedRangesReadsTheStorage(t *testing.T) {
	r, err := NewRegistry(func() uint64 { return 0 })
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if got := scrapeLine(t, r, "osmia_deleted_ranges_waiting"); got != "osmia_deleted_ranges_waiting 0" {
		t.Errorf("before the storage, /metrics has %q, want the gauge at 0", got)
	}
	waiting := 3
	r.WatchDeletedRanges(func() int { return waiting })
	if got := scrapeLine(t, r, "osmia_deleted_ranges_waiting"); got != "osmia_deleted_ranges_waiting 3" {
		t.Errorf("with 3 ranges that wait, /metrics has %q, want the gauge at 3", got)
	}
	waiting = 1024
	if got := scrapeLine(t, r, "osmia_deleted_ranges_waiting"); got != "osmia_deleted_ranges_waiting 1024" {
		t.Errorf("with 1024 ranges that wait, /metrics has %q, want the gauge at 1024", got)
	}
}

// scrapeLine returns the line of the series of the metric name without
// labels in the answer of /metrics of r, or "".
func scrapeLine(t *testing.T, r *Registry, name string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want 200", rec.Code)
	}
	for line := range strings.SplitSeq(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, name+" ") {
			return line
		}
	}
	return ""
}
