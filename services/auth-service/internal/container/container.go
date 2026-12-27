// Package container wires the dependencies of auth-service.
package container

import (
	"context"
	"log/slog"
	"time"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/jobs"
	"github.com/homepage408/golang-microservices/pkg/jwtx"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/config"
	grpcdelivery "github.com/homepage408/golang-microservices/services/auth-service/internal/delivery/grpc"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/infrastructure/password"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/usecase"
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

	producer, err := kafkax.NewProducer(cfg.Kafka, "auth-service")
	if err != nil {
		return err
	}
	m.OnClose("kafka producer", producer.Close)

	// Registration must work while Kafka is down, so this is only a warning.
	checkCtx, cancel := context.WithTimeout(ctx, optionalCheckTimeout)
	defer cancel()
	if err := producer.Ping(checkCtx); err != nil {
		log.Warn("kafka is not reachable yet", "error", err)
	}
	relay := outbox.NewRelay(db, producer, log, outbox.RelayOptions{
		PublishTimeout: min(outbox.DefaultPublishTimeout, cfg.DrainTimeout()),
	})
	m.Go("outbox relay", relay.Run)

	signer, err := jwtx.NewSigner(cfg.JWT.PrivateKey.Reveal(), cfg.JWT.KeyID, cfg.JWT.Issuer, cfg.JWT.Audience, cfg.JWT.TTL)
	if err != nil {
		return err
	}
	sessions := repository.NewSessions(db)
	m.Go("cleanup of sessions", jobs.Every(log, "delete expired sessions", cleanupInterval,
		jobs.Purge(log, "refresh tokens", sessions.DeleteExpired)))
	m.Go("cleanup of outbox", jobs.Every(log, "delete published events", cleanupInterval,
		jobs.Purge(log, "outbox events", func(ctx context.Context, limit int) (int64, error) {
			return outbox.DeletePublished(ctx, db, limit)
		})))

	auth := usecase.New(
		repository.NewUsers(db),
		sessions,
		password.New(password.DefaultParams, cfg.Argon2MaxConcurrency),
		signer,
		usecase.Settings{TokenTTL: cfg.RefreshTTL, FamilyTTL: cfg.FamilyTTL},
		log,
	)

	server, err := grpcx.NewServer(grpcx.ServerOptions{
		Addr: cfg.GRPCAddr, TLS: cfg.TLS, Log: log,
		Allowed:      grpcdelivery.AllowedCallers,
		Ready:        db.Ping,
		DrainTimeout: cfg.DrainTimeout(),
	})
	if err != nil {
		return err
	}
	authv1.RegisterAuthServiceServer(server.Registrar(), grpcdelivery.NewServer(auth))
	m.Go("grpc server", server.Run)
	return nil
}
