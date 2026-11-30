package metrics

import (
	"fmt"

	"github.com/prometheus/procfs"

	"github.com/osmiadb/osmia/internal/gen/defs/metrics"
)

// registerProcess registers the standard metrics of the process. Each one
// reads /proc of this process when the registry collects it. When /proc
// cannot be read, /metrics answers 500.
func registerProcess(reg *metrics.Registry) error {
	stat := func() (procfs.ProcStat, error) {
		p, err := procfs.Self()
		if err != nil {
			return procfs.ProcStat{}, fmt.Errorf("open /proc of this process: %w", err)
		}
		s, err := p.Stat()
		if err != nil {
			return procfs.ProcStat{}, fmt.Errorf("read /proc/self/stat: %w", err)
		}
		return s, nil
	}
	if err := reg.RegisterProcessStartTimeSecondsFunc(func() (float64, error) {
		s, err := stat()
		if err != nil {
			return 0, err
		}
		return s.StartTime()
	}); err != nil {
		return fmt.Errorf("register process_start_time_seconds: %w", err)
	}
	if err := reg.RegisterProcessCpuSecondsTotalFunc(func() (float64, error) {
		s, err := stat()
		return s.CPUTime(), err
	}); err != nil {
		return fmt.Errorf("register process_cpu_seconds_total: %w", err)
	}
	if err := reg.RegisterProcessResidentMemoryBytesFunc(func() (float64, error) {
		s, err := stat()
		return float64(s.ResidentMemory()), err
	}); err != nil {
		return fmt.Errorf("register process_resident_memory_bytes: %w", err)
	}
	if err := reg.RegisterProcessOpenFdsFunc(func() (float64, error) {
		p, err := procfs.Self()
		if err != nil {
			return 0, fmt.Errorf("open /proc of this process: %w", err)
		}
		n, err := p.FileDescriptorsLen()
		if err != nil {
			return 0, fmt.Errorf("read /proc/self/fd: %w", err)
		}
		return float64(n), nil
	}); err != nil {
		return fmt.Errorf("register process_open_fds: %w", err)
	}
	if err := reg.RegisterProcessMaxFdsFunc(func() (float64, error) {
		p, err := procfs.Self()
		if err != nil {
			return 0, fmt.Errorf("open /proc of this process: %w", err)
		}
		l, err := p.Limits()
		if err != nil {
			return 0, fmt.Errorf("read /proc/self/limits: %w", err)
		}
		return float64(l.OpenFiles), nil
	}); err != nil {
		return fmt.Errorf("register process_max_fds: %w", err)
	}
	return nil
}
