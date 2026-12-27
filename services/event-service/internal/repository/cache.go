package repository

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/homepage408/golang-microservices/services/event-service/internal/domain"
)

const (
	// The version must change together with the fields of domain.Event.
	cachePrefix = "event:detail:v1:"
	// cacheTimeout keeps a slow Redis from delaying requests that PostgreSQL
	// can answer.
	cacheTimeout = 200 * time.Millisecond
)

// Cache implements usecase.Cache with Redis.
type Cache struct {
	client *redis.Client
	ttl    time.Duration
	log    *slog.Logger
}

// NewCache returns a cache that keeps events for about ttl.
func NewCache(client *redis.Client, ttl time.Duration, log *slog.Logger) *Cache {
	return &Cache{client, ttl, log}
}

// Get implements usecase.Cache.
func (c *Cache) Get(ctx context.Context, id string) (domain.Event, bool) {
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	raw, err := c.client.Get(ctx, cachePrefix+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return domain.Event{}, false
	}
	var e domain.Event
	if err == nil {
		err = json.Unmarshal(raw, &e)
	}
	if err == nil && (e.ID != id || e.Status != domain.Published) {
		err = errors.New("unexpected content")
	}
	if err != nil {
		c.log.WarnContext(ctx, "event cache not readable", "error", err)
		return domain.Event{}, false
	}
	return e, true
}

// Set implements usecase.Cache. It refuses drafts.
func (c *Cache) Set(ctx context.Context, e domain.Event) {
	if e.Status != domain.Published {
		c.log.ErrorContext(ctx, "a draft must not be cached", "event_id", e.ID)
		return
	}
	raw, err := json.Marshal(e)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
		defer cancel()
		// The jitter keeps entries from expiring all at once.
		jitter := time.Duration(rand.Int64N(int64(c.ttl/5) + 1)) //nolint:gosec // not security related
		err = c.client.Set(ctx, cachePrefix+e.ID, raw, c.ttl-c.ttl/10+jitter).Err()
	}
	if err != nil {
		c.log.WarnContext(ctx, "event cache not writable", "error", err)
	}
}
