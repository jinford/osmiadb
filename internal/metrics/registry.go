// Package metrics holds the registry of the metrics of the server, and
// serves it at /metrics.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry holds the metrics of the server. It is a registry of its own, so
// it has no metric that is not in the list.
type Registry struct {
	reg *prometheus.Registry
}

// NewRegistry returns a Registry with no metrics.
func NewRegistry() *Registry {
	return &Registry{reg: prometheus.NewRegistry()}
}

// Handler returns the handler that serves the metrics in the text format of
// Prometheus.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{})
}
