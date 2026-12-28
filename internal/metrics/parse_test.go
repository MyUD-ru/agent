package metrics

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCPUSampleAllowsMinuteIntervalWithSchedulingDelay(t *testing.T) {
	collector := &Collector{}
	collector.sampleCPU(cpuTimes{total: 100, idle: 20})
	collector.prevAt = time.Now().Add(-61 * time.Second)
	if percent := collector.sampleCPU(cpuTimes{total: 200, idle: 70}); percent == nil || *percent != 50 {
		t.Fatal("CPU usage was discarded for a slightly delayed minute sample")
	}

	collector.prevAt = time.Now().Add(-2 * time.Minute)
	if percent := collector.sampleCPU(cpuTimes{total: 300, idle: 120}); percent != nil {
		t.Fatal("CPU usage should be recalculated from a fresh baseline after a long gap")
	}
}

func TestParseCPUStat(t *testing.T) {
	t.Parallel()
	got, ok := parseCPUStat([]byte("cpu0 1 2 3 4\ncpu  100 20 30 400 50 5 5 10 0 0\n"))
	if !ok {
		t.Fatal("parseCPUStat returned false")
	}
	if got.total != 620 || got.idle != 450 {
		t.Fatalf("parseCPUStat = %+v, want total 620 idle 450", got)
	}
	if _, ok := parseCPUStat([]byte("cpu0 1 2 3 4\n")); ok {
		t.Fatal("parseCPUStat accepted data without the aggregate cpu line")
	}
}

func TestCPUPercent(t *testing.T) {
	t.Parallel()
	got, ok := cpuPercent(cpuTimes{total: 620, idle: 450}, cpuTimes{total: 750, idle: 535})
	if !ok {
		t.Fatal("cpuPercent returned false")
	}
	if got != 34.6 {
		t.Fatalf("cpuPercent = %v, want 34.6", got)
	}
	if _, ok := cpuPercent(cpuTimes{total: 10, idle: 5}, cpuTimes{total: 10, idle: 5}); ok {
		t.Fatal("cpuPercent accepted unchanged counters")
	}
}

func TestParseLoadAvg(t *testing.T) {
	t.Parallel()
	load1, load5, load15, ok := parseLoadAvg([]byte("0.42 0.35 0.28 1/123 4567\n"))
	if !ok {
		t.Fatal("parseLoadAvg returned false")
	}
	if load1 != 0.42 || load5 != 0.35 || load15 != 0.28 {
		t.Fatalf("parseLoadAvg = %v, %v, %v", load1, load5, load15)
	}
}

func TestParseMemInfo(t *testing.T) {
	t.Parallel()
	info := parseMemInfo([]byte("MemTotal:        8388608 kB\n" +
		"MemFree:         2097152 kB\n" +
		"MemAvailable:    3145728 kB\n" +
		"SwapTotal:       1048576 kB\n" +
		"SwapFree:         524288 kB\n"))
	if info.total == nil || *info.total != 8<<30 {
		t.Fatalf("MemTotal = %v, want %d", info.total, uint64(8<<30))
	}
	if info.free == nil || *info.free != 2<<30 {
		t.Fatalf("MemFree = %v, want %d", info.free, uint64(2<<30))
	}
	if info.available == nil || *info.available != 3<<30 {
		t.Fatalf("MemAvailable = %v, want %d", info.available, uint64(3<<30))
	}
	if info.swapTotal == nil || *info.swapTotal != 1<<30 {
		t.Fatalf("SwapTotal = %v, want %d", info.swapTotal, uint64(1<<30))
	}
	if info.swapFree == nil || *info.swapFree != 1<<29 {
		t.Fatalf("SwapFree = %v, want %d", info.swapFree, uint64(1<<29))
	}
}

func TestParseUptime(t *testing.T) {
	t.Parallel()
	got, ok := parseUptime([]byte("12345.67 234.50\n"))
	if !ok || got != 12345 {
		t.Fatalf("parseUptime = %d, %v; want 12345, true", got, ok)
	}
}

func TestCollectorReadsAvailableMetricsAndComputesCPU(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeProcFile(t, root, "stat", "cpu  100 20 30 400 50 5 5 10 0 0\n")
	writeProcFile(t, root, "loadavg", "0.42 0.35 0.28 1/123 4567\n")
	writeProcFile(t, root, "meminfo", "MemTotal: 8388608 kB\nMemAvailable: 3145728 kB\n")
	writeProcFile(t, root, "uptime", "12345.67 234.50\n")

	collector := newCollector(root, func() (uint64, uint64, bool) {
		return 100, 40, true
	})
	first := collector.Collect()
	if first.CPUPercent != nil {
		t.Fatalf("first CPUPercent = %v, want nil", *first.CPUPercent)
	}
	if first.Load1 == nil || *first.Load1 != 0.42 {
		t.Fatalf("Load1 = %v", first.Load1)
	}
	if first.MemoryTotalBytes == nil || *first.MemoryTotalBytes != 8<<30 {
		t.Fatalf("MemoryTotalBytes = %v", first.MemoryTotalBytes)
	}
	if first.MemoryAvailableBytes == nil || *first.MemoryAvailableBytes != 3<<30 {
		t.Fatalf("MemoryAvailableBytes = %v", first.MemoryAvailableBytes)
	}
	if first.DiskTotalBytes == nil || *first.DiskTotalBytes != 100 || first.DiskFreeBytes == nil || *first.DiskFreeBytes != 40 {
		t.Fatalf("disk metrics = %v / %v, want 100 / 40", first.DiskTotalBytes, first.DiskFreeBytes)
	}
	if first.UptimeSeconds == nil || *first.UptimeSeconds != 12345 {
		t.Fatalf("UptimeSeconds = %v", first.UptimeSeconds)
	}
	if first.CPUCores == nil || *first.CPUCores != runtime.NumCPU() {
		t.Fatalf("CPUCores = %v, want %d", first.CPUCores, runtime.NumCPU())
	}

	writeProcFile(t, root, "stat", "cpu  140 20 35 480 55 5 5 10 0 0\n")
	second := collector.Collect()
	if second.CPUPercent == nil || *second.CPUPercent != 34.6 {
		t.Fatalf("second CPUPercent = %v, want 34.6", second.CPUPercent)
	}
}

func TestCollectorOmitsUnavailableMetrics(t *testing.T) {
	t.Parallel()
	collector := newCollector(t.TempDir(), func() (uint64, uint64, bool) {
		return 0, 0, false
	})
	if summary := collector.Collect(); summary.HasValues() {
		t.Fatalf("Collect returned metrics without sources: %+v", summary)
	}
}

func writeProcFile(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}
