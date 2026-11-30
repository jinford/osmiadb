package metrics

import (
	"errors"
	"net/http"
	"net/http/httptest"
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
