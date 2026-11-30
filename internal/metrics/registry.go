// Package metrics holds the metrics that the server records, and serves them
// at /metrics.
package metrics

import (
	"fmt"
	"math"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/osmiadb/osmia/internal/gen/defs/metrics"
	"github.com/osmiadb/osmia/internal/version"
)

// Registry holds the metrics that the server records. The generated package
// registers each of them, so the registry has no metric that is not in the
// list. A metric of the list that the server does not record is not
// registered, so /metrics does not return it.
type Registry struct {
	reg         *metrics.Registry
	rpcRequests *metrics.OsmiaRpcRequestsTotalMetric
	rpcDuration *metrics.OsmiaRpcRequestDurationSecondsMetric
}

// NewRegistry returns a Registry with the metrics that the server records.
// logWriteFailures returns the number
// of log lines that the server could not write.
func NewRegistry(logWriteFailures func() uint64) (*Registry, error) {
	r := &Registry{reg: metrics.NewRegistry()}
	build, err := r.reg.RegisterOsmiaBuildInfo()
	if err != nil {
		return nil, fmt.Errorf("register osmia_build_info: %w", err)
	}
	build.Set(version.String(), version.Commit(), version.GoVersion(), 1)
	if err := r.reg.RegisterOsmiaLogWriteFailuresTotalFunc(func() (float64, error) { return float64(logWriteFailures()), nil }); err != nil {
		return nil, fmt.Errorf("register osmia_log_write_failures_total: %w", err)
	}
	// The server sets the limit once at startup. A runtime with no limit has
	// no series.
	if limit := debug.SetMemoryLimit(-1); limit != math.MaxInt64 {
		if err := r.reg.RegisterOsmiaMemoryLimitBytesFunc(func() (float64, error) { return float64(limit), nil }); err != nil {
			return nil, fmt.Errorf("register osmia_memory_limit_bytes: %w", err)
		}
	}
	if r.rpcRequests, err = r.reg.RegisterOsmiaRpcRequestsTotal(); err != nil {
		return nil, fmt.Errorf("register osmia_rpc_requests_total: %w", err)
	}
	if r.rpcDuration, err = r.reg.RegisterOsmiaRpcRequestDurationSeconds(); err != nil {
		return nil, fmt.Errorf("register osmia_rpc_request_duration_seconds: %w", err)
	}
	if err := registerProcess(r.reg); err != nil {
		return nil, err
	}
	return r, nil
}

// Handler returns the handler that serves the metrics in the text format of
// Prometheus.
func (r *Registry) Handler() http.Handler { return r.reg.Handler() }

// RPCEnded counts one RPC that ended. method is the name of the RPC.
// grpcCode is the name of the gRPC code, such as "OK". reason is the reason
// of the error, or "" when there is none.
func (r *Registry) RPCEnded(method, grpcCode, reason string) {
	r.rpcRequests.Inc(method, grpcCode, reason)
}

// RPCTook records the time d that one RPC took.
func (r *Registry) RPCTook(method string, d time.Duration) {
	r.rpcDuration.Observe(method, d.Seconds())
}
