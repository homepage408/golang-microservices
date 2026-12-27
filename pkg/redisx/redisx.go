// Package redisx creates the Redis client of a service.
package redisx

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/homepage408/golang-microservices/pkg/config"
)

// Config holds the connection settings.
type Config struct {
	Addr         string        `env:"REDIS_ADDR,required,notEmpty"`
	Password     config.Secret `env:"REDIS_PASSWORD,required,notEmpty"`
	TLS          bool          `env:"REDIS_TLS" envDefault:"true"`
	DB           int           `env:"REDIS_DB" envDefault:"0"`
	PoolSize     int           `env:"REDIS_POOL_SIZE" envDefault:"10"`
	MinIdleConns int           `env:"REDIS_MIN_IDLE_CONNS" envDefault:"3"`
}

// Validate checks the settings for the given environment.
func (c Config) Validate(env config.Environment) error {
	var errs []error
	if !env.IsLocal() && !c.TLS {
		errs = append(errs, fmt.Errorf("REDIS_TLS must be true when ENV=%s", env))
	}
	if c.DB < 0 {
		errs = append(errs, errors.New("REDIS_DB must not be negative"))
	}
	if c.PoolSize < 1 || c.MinIdleConns < 0 || c.MinIdleConns > c.PoolSize {
		errs = append(errs, errors.New("REDIS_MIN_IDLE_CONNS must be between 0 and REDIS_POOL_SIZE"))
	}
	return errors.Join(errs...)
}

// SetLogger sends the internal messages of the Redis library to log. Without
// it they reach stderr as plain text. The setting is global, so call it once
// at startup.
func SetLogger(log *slog.Logger) { redis.SetLogger(redisLogger{log}) }

type redisLogger struct{ log *slog.Logger }

func (l redisLogger) Printf(ctx context.Context, format string, v ...any) {
	l.log.WarnContext(ctx, "redis client", "detail", fmt.Sprintf(format, v...))
}

// New returns a client that connects on first use, because services must keep
// working while Redis is down. The caller must close the client.
func New(c Config) *redis.Client {
	opts := &redis.Options{
		Addr:         c.Addr,
		Password:     c.Password.Reveal(),
		DB:           c.DB,
		PoolSize:     c.PoolSize,
		MinIdleConns: c.MinIdleConns,
		DialTimeout:  5 * time.Second,
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 3 * time.Second,
		// Lets callers set shorter deadlines per operation.
		ContextTimeoutEnabled: true,
	}
	if c.TLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return redis.NewClient(opts)
}
