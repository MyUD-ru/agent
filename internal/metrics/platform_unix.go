//go:build !windows

package metrics

func platformCollector() *Collector {
	return newCollector("/proc", rootDiskUsage)
}
