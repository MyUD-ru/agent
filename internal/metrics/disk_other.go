//go:build !linux

package metrics

func rootDiskUsage() (total, free uint64, ok bool) {
	return 0, 0, false
}
