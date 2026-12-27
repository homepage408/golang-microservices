package jobs

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
)

func TestEvery(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		start, runs := time.Now(), []time.Duration{}
		job := Every(slog.New(slog.DiscardHandler), "test", 24*time.Hour, func(context.Context) error {
			runs = append(runs, time.Since(start))
			switch len(runs) {
			case 1:
				panic("first run")
			case 2:
				return errors.New("second run")
			case 3:
				cancel()
			}
			return nil
		})
		if err := job(ctx); err != nil {
			t.Fatal(err)
		}
		if len(runs) != 3 || runs[0] > time.Minute {
			t.Fatalf("runs = %v", runs)
		}
		for i := 1; i < len(runs); i++ {
			if gap := runs[i] - runs[i-1]; gap < 21*time.Hour || gap > 24*time.Hour {
				t.Errorf("pause %d = %s", i, gap)
			}
		}
	})
}

func TestPurge(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	left := int64(1200)
	remove := func(_ context.Context, limit int) (int64, error) {
		n := min(left, int64(limit))
		left -= n
		return n, nil
	}
	if err := Purge(log, "rows", remove)(t.Context()); err != nil || left != 0 {
		t.Errorf("error %v, %d rows left", err, left)
	}

	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	endless := func(context.Context, int) (int64, error) { calls++; cancel(); return 1, nil }
	if err := Purge(log, "rows", endless)(ctx); err != nil || calls != 1 {
		t.Errorf("error %v after %d calls, want to stop after one", err, calls)
	}
}
