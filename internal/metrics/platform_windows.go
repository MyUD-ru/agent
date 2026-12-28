package metrics

import (
	"os"
	"path/filepath"
	"unsafe"

	"github.com/MyUD-ru/agent/internal/protocol"
	"golang.org/x/sys/windows"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	getSystemTimes       = kernel32.NewProc("GetSystemTimes")
	globalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	getTickCount64       = kernel32.NewProc("GetTickCount64")
)

type memoryStatus struct {
	length, load                     uint32
	totalPhysical, availablePhysical uint64
	totalPageFile, availablePageFile uint64
	totalVirtual, availableVirtual   uint64
	availableExtendedVirtual         uint64
}

func platformCollector() *Collector {
	return &Collector{native: windowsMetrics}
}

func windowsMetrics() (protocol.Metrics, cpuTimes, bool) {
	var summary protocol.Metrics
	var memory memoryStatus
	memory.length = uint32(unsafe.Sizeof(memory))
	if ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memory))); ok != 0 && memory.totalPhysical > 0 {
		summary.MemoryTotalBytes = &memory.totalPhysical
		summary.MemoryAvailableBytes = &memory.availablePhysical
	}
	ticks, _, _ := getTickCount64.Call()
	uptime := uint64(ticks) / 1000
	summary.UptimeSeconds = &uptime

	if systemDir, err := windows.GetSystemDirectory(); err == nil {
		if volume := filepath.VolumeName(systemDir); volume != "" {
			var total, free uint64
			if err := windows.GetDiskFreeSpaceEx(windows.StringToUTF16Ptr(volume+string(os.PathSeparator)), nil, &total, &free); err == nil && total > 0 {
				summary.DiskTotalBytes = &total
				summary.DiskFreeBytes = &free
			}
		}
	}

	var idle, kernel, user windows.Filetime
	ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	ticksOf := func(value windows.Filetime) uint64 {
		return uint64(value.HighDateTime)<<32 | uint64(value.LowDateTime)
	}
	return summary, cpuTimes{total: ticksOf(kernel) + ticksOf(user), idle: ticksOf(idle)}, ok != 0
}
