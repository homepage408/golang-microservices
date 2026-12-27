package ratelimit

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestLocalLimit(t *testing.T) {
	t.Parallel()
	l := newLocal(100)
	limit := Limit{Count: 5, Per: time.Minute}
	now := time.Now()

	for i := range 5 {
		if _, ok := l.allow("a", limit, now); !ok {
			t.Fatalf("action %d was refused", i+1)
		}
	}
	if wait, ok := l.allow("a", limit, now); ok || wait != 12*time.Second {
		t.Errorf("sixth action: allowed %v, wait %s, want 12s", ok, wait)
	}
	if _, ok := l.allow("b", limit, now); !ok {
		t.Error("another key was refused")
	}
	if _, ok := l.allow("a", limit, now.Add(11*time.Second)); ok {
		t.Error("allowed again too early")
	}
	if _, ok := l.allow("a", limit, now.Add(12*time.Second)); !ok {
		t.Error("still refused after the wait")
	}
	if _, ok := l.allow("a", limit, now.Add(12*time.Second)); ok {
		t.Error("the wait refilled more than one action")
	}
}

func TestLocalMemoryIsBounded(t *testing.T) {
	t.Parallel()
	l := newLocal(100)
	limit := Limit{Count: 5, Per: time.Minute}
	now := time.Now()
	for i := range 1000 {
		if _, ok := l.allow(fmt.Sprint(i), limit, now); !ok {
			t.Fatalf("new key %d was refused", i)
		}
	}
	if len(l.full) != 100 {
		t.Errorf("%d entries, want 100", len(l.full))
	}
	l.allow("later", limit, now.Add(time.Hour))
	if len(l.full) != 1 {
		t.Errorf("%d entries after all others expired, want 1", len(l.full))
	}
}

func TestLimitsWithoutRedis(t *testing.T) {
	t.Parallel()
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	var logs bytes.Buffer
	l := New(client, slog.New(slog.NewJSONHandler(&logs, nil)))

	var allowed int
	for range 20 {
		if _, ok := l.Allow(t.Context(), "a", Limit{Count: 5, Per: time.Hour}); ok {
			allowed++
		}
	}
	if allowed != 5 {
		t.Errorf("%d actions allowed, want 5", allowed)
	}
	if n := strings.Count(logs.String(), "falls back"); n != 1 {
		t.Errorf("the outage was logged %d times, want once per pause", n)
	}
}
