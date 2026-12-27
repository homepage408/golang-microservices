// Package backoff spaces out retries.
package backoff

import (
	"context"
	"math/rand/v2"
	"time"
)

// Delay returns the pause after the given failed attempt, counted from 1. It
// doubles from lowest up to highest. Up to half of it is random, so that
// several processes do not retry at the same moment.
func Delay(attempt int, lowest, highest time.Duration) time.Duration {
	d := lowest
	for i := 1; i < attempt && d < highest; i++ {
		d *= 2
	}
	d = min(d, highest)
	return d - Jitter(d/2)
}

// Jitter returns a random duration from 0 to limit.
func Jitter(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(limit) + 1)) //nolint:gosec // not security related
}

// Sleep waits for d. It returns false when ctx is done first.
func Sleep(ctx context.Context, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
