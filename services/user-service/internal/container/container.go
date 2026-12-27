// Package container wires the dependencies of user-service.
package container

import (
	"context"
	"log/slog"
	"time"

	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/pkg/redisx"
	"github.com/homepage408/golang-microservices/services/user-service/internal/config"
	"github.com/homepage408/golang-microservices/services/user-service/internal/delivery/consumer"
	grpcdelivery "github.com/homepage408/golang-microservices/services/user-service/internal/delivery/grpc"
	"github.com/homepage408/golang-microservices/services/user-service/internal/infrastructure/authclient"
	"github.com/homepage408/golang-microservices/services/user-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/user-service/internal/usecase"
)

const (
	serviceName          = "user-service"
	optionalCheckTimeout = 3 * time.Second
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

	producer, err := kafkax.NewProducer(cfg.Kafka, serviceName)
	if err != nil {
		return err
	}
	m.OnClose("kafka producer", producer.Close)

	// Profiles are served without cache or events, so these are only warnings.
	checkCtx, cancel := context.WithTimeout(ctx, optionalCheckTimeout)
	defer cancel()
	if err := redis.Ping(checkCtx).Err(); err != nil {
		log.Warn("redis is not reachable yet", "error", err)
	}
	if err := producer.Ping(checkCtx); err != nil {
		log.Warn("kafka is not reachable yet", "error", err)
	}

	authConn, err := authclient.Dial(cfg.AuthAddr, cfg.TLS)
	if err != nil {
		return err
	}
	m.OnClose("auth client", func(context.Context) error { return authConn.Close() })

	repo := repository.NewProfiles(db)
	profiles := usecase.New(repo, repository.NewCache(redis, cfg.CacheTTL, log), authclient.New(authConn), log)

	registrations, err := kafkax.NewConsumer(cfg.Kafka, kafkax.ConsumerOptions{
		Service: serviceName, Topic: events.UserRegistered,
		Handler:        consumer.UserRegistered(repo),
		DeadLetters:    producer,
		Log:            log,
		HandlerTimeout: min(kafkax.DefaultHandlerTimeout, cfg.DrainTimeout()),
	})
	if err != nil {
		return err
	}
	m.OnClose("kafka consumer", func(context.Context) error { return registrations.Close() })
	m.Go("consumer of "+events.UserRegistered, registrations.Run)

	server, err := grpcx.NewServer(grpcx.ServerOptions{
		Addr: cfg.GRPCAddr, TLS: cfg.TLS, Log: log,
		Allowed:      grpcdelivery.AllowedCallers,
		Ready:        db.Ping,
		DrainTimeout: cfg.DrainTimeout(),
	})
	if err != nil {
		return err
	}
	userv1.RegisterUserServiceServer(server.Registrar(), grpcdelivery.NewServer(profiles))
	m.Go("grpc server", server.Run)
	return nil
}
