// Package jobs runs recurring work inside a service.
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/homepage408/golang-microservices/pkg/backoff"
)

const (
	batchSize  = 500
	batchPause = 100 * time.Millisecond
)

// Every returns a component for lifecycle.Manager.Go that calls run shortly
// after the start and then once per interval. The random part of the pauses, a
// tenth of the interval at most, keeps replicas apart. A failed or panicking
// run is logged, and the next one happens as planned.
func Every(log *slog.Logger, name string, interval time.Duration, run func(context.Context) error) func(context.Context) error {
	log = log.With("job", name)
	return func(ctx context.Context) error {
		for wait := backoff.Jitter(min(interval/10, time.Minute)); backoff.Sleep(ctx, wait); wait = interval - backoff.Jitter(interval/10) {
			if err := safely(ctx, log, run); err != nil && ctx.Err() == nil {
				log.Error("job failed", "error", err)
			}
		}
		return nil
	}
}

func safely(ctx context.Context, log *slog.Logger, run func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("job panicked", "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return run(ctx)
}

// Purge returns a job that calls remove until nothing is left. Small batches
// keep locks short, and a shutdown only has to wait for one of them.
func Purge(log *slog.Logger, what string, remove func(ctx context.Context, limit int) (int64, error)) func(context.Context) error {
	return func(ctx context.Context) error {
		var total int64
		for {
			n, err := remove(ctx, batchSize)
			total += n
			if err != nil {
				return fmt.Errorf("after removing %d %s: %w", total, what, err)
			}
			if n == 0 {
				log.Info("old data removed", "what", what, "count", total)
				return nil
			}
			if !backoff.Sleep(ctx, batchPause) {
				return nil
			}
		}
	}
}
