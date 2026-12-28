// Package metrics collects a best-effort summary of load on the local machine.
// Every value is optional: metrics that the operating system does not expose
// are left unset, and the agent omits them from the message sent to the hub.
package metrics

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/MyUD-ru/agent/internal/protocol"
)

// maxCPUInterval bounds the gap between two CPU samples. After a longer gap
// (for example, a disconnected session) the next sample only re-establishes
// the baseline instead of reporting an average over the whole gap.
const maxCPUInterval = 60 * time.Second

// Collector owns the previous CPU counters needed to compute usage between
// two calls. It is safe for concurrent use.
type Collector struct {
	procRoot string
	disk     func() (total, free uint64, ok bool)
	native   func() (protocol.Metrics, cpuTimes, bool)

	mu       sync.Mutex
	prevCPU  cpuTimes
	havePrev bool
	prevAt   time.Time
}

// NewCollector returns the default collector for the current platform.
func NewCollector() *Collector {
	return platformCollector()
}

func newCollector(procRoot string, disk func() (total, free uint64, ok bool)) *Collector {
	return &Collector{
		procRoot: procRoot,
		disk:     disk,
	}
}

// Collect reads the current summary. It never returns an error: unavailable
// sources are simply omitted. The first call establishes the CPU baseline, so
// CPU usage is reported from the second call onward.
func (c *Collector) Collect() protocol.Metrics {
	c.mu.Lock()
	defer c.mu.Unlock()

	var summary protocol.Metrics

	if c.native != nil {
		summary, current, ok := c.native()
		if ok {
			summary.CPUPercent = c.sampleCPU(current)
		}
		return includeCPUCores(summary)
	}

	if data, err := os.ReadFile(filepath.Join(c.procRoot, "stat")); err == nil {
		if current, ok := parseCPUStat(data); ok {
			summary.CPUPercent = c.sampleCPU(current)
		}
	}

	if data, err := os.ReadFile(filepath.Join(c.procRoot, "loadavg")); err == nil {
		if load1, load5, load15, ok := parseLoadAvg(data); ok {
			summary.Load1 = &load1
			summary.Load5 = &load5
			summary.Load15 = &load15
		}
	}

	if data, err := os.ReadFile(filepath.Join(c.procRoot, "meminfo")); err == nil {
		info := parseMemInfo(data)
		if info.total != nil {
			summary.MemoryTotalBytes = info.total
		}
		if info.free != nil {
			summary.MemoryFreeBytes = info.free
		}
		if info.available != nil {
			summary.MemoryAvailableBytes = info.available
		}
		if info.swapTotal != nil {
			summary.SwapTotalBytes = info.swapTotal
		}
		if info.swapFree != nil {
			summary.SwapFreeBytes = info.swapFree
		}
	}

	if data, err := os.ReadFile(filepath.Join(c.procRoot, "uptime")); err == nil {
		if seconds, ok := parseUptime(data); ok {
			summary.UptimeSeconds = &seconds
		}
	}

	if c.disk != nil {
		if total, free, ok := c.disk(); ok && total > 0 {
			summary.DiskTotalBytes = &total
			summary.DiskFreeBytes = &free
		}
	}

	return includeCPUCores(summary)
}

func (c *Collector) sampleCPU(current cpuTimes) *float64 {
	now := time.Now()
	var result *float64
	if c.havePrev && now.Sub(c.prevAt) <= maxCPUInterval {
		if percent, ok := cpuPercent(c.prevCPU, current); ok {
			result = &percent
		}
	}
	c.prevCPU, c.havePrev, c.prevAt = current, true, now
	return result
}

func includeCPUCores(summary protocol.Metrics) protocol.Metrics {
	if summary.HasValues() {
		if cores := runtime.NumCPU(); cores > 0 {
			summary.CPUCores = &cores
		}
	}

	return summary
}
