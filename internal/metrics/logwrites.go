package metrics

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/jinford/osmiadb/internal/gen/defs/metrics"
)

// RegisterLogWriteFailures adds the metric osmia_log_write_failures_total.
// Its value is what failures returns when /metrics is read.
func (r *Registry) RegisterLogWriteFailures(failures func() uint64) error {
	m := metrics.OsmiaLogWriteFailuresTotal
	return r.reg.Register(prometheus.NewCounterFunc(
		prometheus.CounterOpts{Name: m.Name(), Help: m.Description()},
		func() float64 { return float64(failures()) },
	))
}
