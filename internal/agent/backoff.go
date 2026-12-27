package agent

import (
	"math/rand/v2"
	"time"
)

// nextDelay doubles current but never exceeds max.
func nextDelay(current, max time.Duration) time.Duration {
	if current <= 0 {
		return max
	}
	if current >= max || current > max/2 {
		return max
	}
	return current * 2
}

// jitter returns d with a random ±20% adjustment.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	spread := int64(d) / 5
	if spread <= 0 {
		return d
	}
	return d + time.Duration(rand.Int64N(2*spread+1)-spread)
}
