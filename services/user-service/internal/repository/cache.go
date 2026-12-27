package repository

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/homepage408/golang-microservices/services/user-service/internal/domain"
)

const (
	cachePrefix = "user:profile:v1:"
	// cacheTimeout keeps a slow Redis from delaying requests that PostgreSQL
	// can answer.
	cacheTimeout = 200 * time.Millisecond
)

type cachedProfile struct {
	Email     string    `json:"email"`
	FullName  string    `json:"full_name"`
	CreatedAt time.Time `json:"created_at"`
}

// Cache implements usecase.Cache with Redis.
type Cache struct {
	client *redis.Client
	ttl    time.Duration
	log    *slog.Logger
}

// NewCache returns a cache that keeps profiles for about ttl.
func NewCache(client *redis.Client, ttl time.Duration, log *slog.Logger) *Cache {
	return &Cache{client, ttl, log}
}

// Get implements usecase.Cache.
func (c *Cache) Get(ctx context.Context, userID string) (domain.Profile, bool) {
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	raw, err := c.client.Get(ctx, cachePrefix+userID).Bytes()
	if errors.Is(err, redis.Nil) {
		return domain.Profile{}, false
	}
	var p cachedProfile
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	if err != nil {
		c.log.WarnContext(ctx, "profile cache not readable", "error", err)
		return domain.Profile{}, false
	}
	return domain.Profile{UserID: userID, Email: p.Email, FullName: p.FullName, CreatedAt: p.CreatedAt}, true
}

// Set implements usecase.Cache.
func (c *Cache) Set(ctx context.Context, p domain.Profile) {
	raw, err := json.Marshal(cachedProfile{p.Email, p.FullName, p.CreatedAt})
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
		defer cancel()
		// The jitter keeps entries from expiring all at once.
		jitter := time.Duration(rand.Int64N(int64(c.ttl/5) + 1)) //nolint:gosec // not security related
		err = c.client.Set(ctx, cachePrefix+p.UserID, raw, c.ttl-c.ttl/10+jitter).Err()
	}
	if err != nil {
		c.log.WarnContext(ctx, "profile cache not writable", "error", err)
	}
}
