//go:build !linux

package metrics

import "github.com/osmiadb/osmia/internal/gen/defs/metrics"

// registerProcess registers no metric, because the package reads the
// standard metrics of the process only from /proc of Linux.
func registerProcess(*metrics.Registry) error { return nil }
