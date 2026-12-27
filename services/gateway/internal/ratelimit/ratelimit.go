// Package ratelimit limits how often a client may do something. The counters
// live in Redis; while Redis is down, each gateway counts on its own.
package ratelimit

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	keyPrefix    = "rl:"
	redisTimeout = 200 * time.Millisecond
	// redisPause is how long Redis is skipped after a failure, so that not
	// every request has to wait for the timeout.
	redisPause = time.Second
	maxLocal   = 10_000
)

// Limit allows Count actions at once, refilled evenly over Per.
type Limit struct {
	Count int64
	Per   time.Duration
}

// Limiter counts actions per key.
type Limiter struct {
	client    *redis.Client
	log       *slog.Logger
	local     *local
	skipUntil atomic.Int64
}

// New returns a limiter that uses client.
func New(client *redis.Client, log *slog.Logger) *Limiter {
	return &Limiter{client: client, log: log, local: newLocal(maxLocal)}
}

// The generic cell rate algorithm: one timestamp per key says when the
// allowance is full again. All times are in microseconds of the Redis clock.
var script = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000000 + t[2]
local per, count = tonumber(ARGV[1]), tonumber(ARGV[2])
local full = math.max(tonumber(redis.call('GET', KEYS[1]) or 0), now) + per / count
local wait = full - per - now
if wait > 0 then
	return math.ceil(wait)
end
redis.call('SET', KEYS[1], string.format('%.0f', full), 'PX', math.ceil((full - now) / 1000))
return 0
`)

// Allow records one action. When the limit is reached, it returns how long to
// wait before the next one.
func (l *Limiter) Allow(ctx context.Context, key string, limit Limit) (wait time.Duration, allowed bool) {
	now := time.Now()
	if now.UnixNano() >= l.skipUntil.Load() {
		redisCtx, cancel := context.WithTimeout(ctx, redisTimeout)
		defer cancel()
		micros, err := script.Run(redisCtx, l.client, []string{keyPrefix + key}, limit.Per.Microseconds(), limit.Count).Int64()
		if err == nil {
			return time.Duration(micros) * time.Microsecond, micros == 0
		}
		// A client that disconnects says nothing about Redis.
		if ctx.Err() == nil {
			l.skipUntil.Store(now.Add(redisPause).UnixNano())
			l.log.WarnContext(ctx, "rate limit falls back to memory", "error", err)
		}
	}
	return l.local.allow(key, limit, now)
}

// local is the same algorithm in memory.
type local struct {
	mu   sync.Mutex
	max  int
	full map[string]time.Time
}

func newLocal(size int) *local { return &local{max: size, full: make(map[string]time.Time)} }

func (l *local) allow(key string, limit Limit, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	full, known := l.full[key]
	if full.Before(now) {
		full = now
	}
	full = full.Add(limit.Per / time.Duration(limit.Count))
	if wait := full.Add(-limit.Per).Sub(now); wait > 0 {
		return wait, false
	}
	if !known && len(l.full) >= l.max {
		l.makeRoom(now)
	}
	l.full[key] = full
	return 0, true
}

// makeRoom drops all entries that no longer matter, or any single one when all
// of them do. Memory stays bounded even under a flood of addresses.
func (l *local) makeRoom(now time.Time) {
	for key, full := range l.full {
		if !full.After(now) {
			delete(l.full, key)
		}
	}
	for key := range l.full {
		if len(l.full) < l.max {
			return
		}
		delete(l.full, key)
	}
}
