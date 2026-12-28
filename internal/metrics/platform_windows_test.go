package metrics

import (
	"testing"
	"time"
)

func TestWindowsCollectorReportsSystemMetrics(t *testing.T) {
	collector := NewCollector()
	first := collector.Collect()
	if first.CPUCores == nil || first.MemoryTotalBytes == nil || first.MemoryAvailableBytes == nil ||
		first.DiskTotalBytes == nil || first.DiskFreeBytes == nil || first.UptimeSeconds == nil {
		t.Fatalf("Windows system metrics are incomplete: %+v", first)
	}
	time.Sleep(100 * time.Millisecond)
	next := collector.Collect()
	if next.CPUPercent == nil || *next.CPUPercent < 0 || *next.CPUPercent > 100 {
		t.Fatalf("Windows CPU usage is invalid: %+v", next.CPUPercent)
	}
	if next.Load1 != nil || next.Load5 != nil || next.Load15 != nil {
		t.Fatal("Windows must not report Linux load averages")
	}
}
