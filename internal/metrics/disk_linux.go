//go:build linux

package metrics

import "syscall"

func rootDiskUsage() (total, free uint64, ok bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil {
		return 0, 0, false
	}
	blockSize := uint64(stat.Bsize)
	if blockSize == 0 {
		return 0, 0, false
	}
	return stat.Blocks * blockSize, stat.Bavail * blockSize, true
}
