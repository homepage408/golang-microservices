package backoff

import (
	"context"
	"testing"
	"time"
)

func TestDelay(t *testing.T) {
	t.Parallel()
	for attempt, full := range map[int]time.Duration{
		0: time.Second, 1: time.Second, 2: 2 * time.Second, 4: 8 * time.Second,
		5: 10 * time.Second, 1_000_000: 10 * time.Second,
	} {
		for range 100 {
			if d := Delay(attempt, time.Second, 10*time.Second); d < full/2 || d > full {
				t.Fatalf("Delay(%d) = %s, want between %s and %s", attempt, d, full/2, full)
			}
		}
	}
}

func TestSleep(t *testing.T) {
	t.Parallel()
	if !Sleep(t.Context(), time.Millisecond) {
		t.Error("Sleep() was interrupted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(10*time.Millisecond, cancel)
	if Sleep(ctx, time.Hour) || Sleep(ctx, 0) {
		t.Error("Sleep() ignored the context")
	}
}
