package metrics

import (
	"math"
	"strconv"
	"strings"
)

const kibibyte = 1024

type cpuTimes struct {
	total uint64
	idle  uint64
}

type memInfo struct {
	total     *uint64
	free      *uint64
	available *uint64
	swapTotal *uint64
	swapFree  *uint64
}

func parseCPUStat(data []byte) (cpuTimes, bool) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "cpu" {
			continue
		}
		if len(fields) < 5 {
			return cpuTimes{}, false
		}
		var values [8]uint64
		for i := 1; i < len(fields) && i-1 < len(values); i++ {
			value, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				return cpuTimes{}, false
			}
			values[i-1] = value
		}
		var total uint64
		for _, value := range values {
			total += value
		}
		return cpuTimes{total: total, idle: values[3] + values[4]}, true
	}
	return cpuTimes{}, false
}

func cpuPercent(previous, current cpuTimes) (float64, bool) {
	if current.total <= previous.total || current.idle < previous.idle {
		return 0, false
	}
	total := current.total - previous.total
	idle := current.idle - previous.idle
	if idle > total {
		idle = total
	}
	percent := float64(total-idle) / float64(total) * 100
	percent = math.Round(percent*10) / 10
	percent = math.Max(0, math.Min(100, percent))
	return percent, true
}

func parseLoadAvg(data []byte) (float64, float64, float64, bool) {
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	var values [3]float64
	for i := range values {
		value, err := strconv.ParseFloat(fields[i], 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return 0, 0, 0, false
		}
		values[i] = value
	}
	return values[0], values[1], values[2], true
}

func parseMemInfo(data []byte) memInfo {
	var info memInfo
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		kibibytes, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil || kibibytes > ^uint64(0)/kibibyte {
			continue
		}
		switch strings.TrimSpace(key) {
		case "MemTotal":
			info.total = kibibytesToBytes(kibibytes)
		case "MemFree":
			info.free = kibibytesToBytes(kibibytes)
		case "MemAvailable":
			info.available = kibibytesToBytes(kibibytes)
		case "SwapTotal":
			info.swapTotal = kibibytesToBytes(kibibytes)
		case "SwapFree":
			info.swapFree = kibibytesToBytes(kibibytes)
		}
	}
	return info
}

func kibibytesToBytes(kibibytes uint64) *uint64 {
	bytes := kibibytes * kibibyte
	return &bytes
}

func parseUptime(data []byte) (uint64, bool) {
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, false
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds > 1e18 {
		return 0, false
	}
	return uint64(seconds), true
}
