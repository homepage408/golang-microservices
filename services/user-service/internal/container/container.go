// Package container wires the dependencies of user-service.
package container

import (
	"context"
	"log/slog"
	"time"

	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/pkg/redisx"
	"github.com/homepage408/golang-microservices/services/user-service/internal/config"
)

const optionalCheckTimeout = 3 * time.Second

// Build creates all dependencies and registers them with m. When it fails, the
// caller must close m to release what was already created.
func Build(ctx context.Context, cfg config.Config, log *slog.Logger, m *lifecycle.Manager) error {
	db, err := postgres.Open(ctx, cfg.DB)
	if err != nil {
		return err
	}
	m.OnClose("postgres", func(context.Context) error { db.Close(); return nil })

	redisx.SetLogger(log)
	redis := redisx.New(cfg.Redis)
	m.OnClose("redis", func(context.Context) error { return redis.Close() })

	kafka, err := kafkax.NewClient(cfg.Kafka, "user-service")
	if err != nil {
		return err
	}
	m.OnClose("kafka", func(context.Context) error { return kafka.Close() })

	// Profiles are served without cache or events, so these are only warnings.
	checkCtx, cancel := context.WithTimeout(ctx, optionalCheckTimeout)
	defer cancel()
	if err := redis.Ping(checkCtx).Err(); err != nil {
		log.Warn("redis is not reachable yet", "error", err)
	}
	if err := kafkax.Ping(checkCtx, kafka); err != nil {
		log.Warn("kafka is not reachable yet", "error", err)
	}
	return nil
}
