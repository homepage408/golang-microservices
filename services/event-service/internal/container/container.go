// Package container wires the dependencies of event-service.
package container

import (
	"context"
	"log/slog"
	"time"

	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/jobs"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/pkg/redisx"
	"github.com/homepage408/golang-microservices/services/event-service/internal/config"
	grpcdelivery "github.com/homepage408/golang-microservices/services/event-service/internal/delivery/grpc"
	"github.com/homepage408/golang-microservices/services/event-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/event-service/internal/usecase"
)

const (
	optionalCheckTimeout = 3 * time.Second
	cleanupInterval      = 24 * time.Hour
)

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

	producer, err := kafkax.NewProducer(cfg.Kafka, "event-service")
	if err != nil {
		return err
	}
	m.OnClose("kafka producer", producer.Close)

	// Events are served without cache and can be published without Kafka, so
	// these are only warnings.
	checkCtx, cancel := context.WithTimeout(ctx, optionalCheckTimeout)
	defer cancel()
	if err := redis.Ping(checkCtx).Err(); err != nil {
		log.Warn("redis is not reachable yet", "error", err)
	}
	if err := producer.Ping(checkCtx); err != nil {
		log.Warn("kafka is not reachable yet", "error", err)
	}

	relay := outbox.NewRelay(db, producer, log, outbox.RelayOptions{
		PublishTimeout: min(outbox.DefaultPublishTimeout, cfg.DrainTimeout()),
	})
	m.Go("outbox relay", relay.Run)
	m.Go("cleanup of outbox", jobs.Every(log, "delete published events", cleanupInterval,
		jobs.Purge(log, "outbox events", func(ctx context.Context, limit int) (int64, error) {
			return outbox.DeletePublished(ctx, db, limit)
		})))

	events := usecase.New(repository.NewEvents(db), repository.NewCache(redis, cfg.CacheTTL, log), log)
	server, err := grpcx.NewServer(grpcx.ServerOptions{
		Addr: cfg.GRPCAddr, TLS: cfg.TLS, Log: log,
		Allowed:      grpcdelivery.AllowedCallers,
		Ready:        db.Ping,
		DrainTimeout: cfg.DrainTimeout(),
	})
	if err != nil {
		return err
	}
	eventv1.RegisterEventServiceServer(server.Registrar(), grpcdelivery.NewServer(events))
	m.Go("grpc server", server.Run)
	return nil
}
