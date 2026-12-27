//go:build integration

package ratelimit

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homepage408/golang-microservices/pkg/redisx"
	"github.com/homepage408/golang-microservices/pkg/testkit"
)

func TestRedisLimit(t *testing.T) {
	t.Parallel()
	server := testkit.StartRedis(t)
	client := redisx.New(server.Config)
	t.Cleanup(func() { _ = client.Close() })
	// Two gateways share the counters.
	limiters := []*Limiter{New(client, slog.New(slog.DiscardHandler)), New(client, slog.New(slog.DiscardHandler))}
	ctx := t.Context()

	hourly := Limit{Count: 5, Per: time.Hour}
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if _, ok := limiters[i%2].Allow(context.Background(), "burst", hourly); ok {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := allowed.Load(); n != 5 {
		t.Errorf("%d concurrent actions allowed, want 5", n)
	}
	wait, ok := limiters[0].Allow(ctx, "burst", hourly)
	if ok || wait < 11*time.Minute || wait > 12*time.Minute {
		t.Errorf("allowed %v, wait %s, want about 12 minutes", ok, wait)
	}
	if ttl := client.PTTL(ctx, keyPrefix+"burst").Val(); ttl < 59*time.Minute || ttl > time.Hour {
		t.Errorf("key expires in %s, want about 1 hour", ttl)
	}

	// The returned wait is exact: retrying after it works.
	fast := Limit{Count: 2, Per: 400 * time.Millisecond}
	for range 2 {
		if _, ok := limiters[0].Allow(ctx, "fast", fast); !ok {
			t.Fatal("refused within the limit")
		}
	}
	if wait, ok = limiters[0].Allow(ctx, "fast", fast); ok {
		t.Fatal("allowed above the limit")
	}
	time.Sleep(wait)
	if _, ok := limiters[0].Allow(ctx, "fast", fast); !ok {
		t.Error("still refused after the wait")
	}

	server.Stop(t)
	allowed.Store(0)
	for range 10 {
		if _, ok := limiters[0].Allow(ctx, "outage", hourly); ok {
			allowed.Add(1)
		}
	}
	if n := allowed.Load(); n != 5 {
		t.Errorf("%d actions allowed without Redis, want 5", n)
	}
}
