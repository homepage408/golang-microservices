// Package container wires the dependencies of booking-service.
package container

import (
	"context"
	"log/slog"
	"time"

	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/jobs"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/config"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/delivery/consumer"
	grpcdelivery "github.com/homepage408/golang-microservices/services/booking-service/internal/delivery/grpc"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/usecase"
)

const (
	serviceName          = "booking-service"
	optionalCheckTimeout = 3 * time.Second
	cleanupInterval      = 24 * time.Hour
	stockCheckInterval   = 5 * time.Minute
)

// Build creates all dependencies and registers them with m. When it fails, the
// caller must close m to release what was already created.
func Build(ctx context.Context, cfg config.Config, log *slog.Logger, m *lifecycle.Manager) error {
	db, err := postgres.Open(ctx, cfg.DB)
	if err != nil {
		return err
	}
	m.OnClose("postgres", func(context.Context) error { db.Close(); return nil })

	producer, err := kafkax.NewProducer(cfg.Kafka, serviceName)
	if err != nil {
		return err
	}
	m.OnClose("kafka producer", producer.Close)
	// Known events can be booked without Kafka, so this is only a warning.
	checkCtx, cancel := context.WithTimeout(ctx, optionalCheckTimeout)
	defer cancel()
	if err := producer.Ping(checkCtx); err != nil {
		log.Warn("kafka is not reachable yet", "error", err)
	}

	repo := repository.NewBookings(db)
	bookings := usecase.New(repo, cfg.HoldTTL, log)

	for topic, handler := range map[string]kafkax.Handler{
		events.EventPublished:   consumer.EventPublished(repo),
		events.PaymentSucceeded: consumer.PaymentSucceeded(bookings),
	} {
		c, err := kafkax.NewConsumer(cfg.Kafka, kafkax.ConsumerOptions{
			Service: serviceName, Topic: topic,
			Handler:        handler,
			DeadLetters:    producer,
			Log:            log,
			HandlerTimeout: min(kafkax.DefaultHandlerTimeout, cfg.DrainTimeout()),
		})
		if err != nil {
			return err
		}
		m.OnClose("consumer of "+topic, func(context.Context) error { return c.Close() })
		m.Go("consumer of "+topic, c.Run)
	}

	relay := outbox.NewRelay(db, producer, log, outbox.RelayOptions{
		PublishTimeout: min(outbox.DefaultPublishTimeout, cfg.DrainTimeout()),
	})
	m.Go("outbox relay", relay.Run)
	m.Go("expiry of bookings", jobs.Every(log, "expire bookings", cfg.ExpiryInterval, bookings.ExpireDue))
	m.Go("check of the stock", jobs.Every(log, "check stock", stockCheckInterval, bookings.CheckStock))
	m.Go("cleanup of outbox", jobs.Every(log, "delete published events", cleanupInterval,
		jobs.Purge(log, "outbox events", func(ctx context.Context, limit int) (int64, error) {
			return outbox.DeletePublished(ctx, db, limit)
		})))

	server, err := grpcx.NewServer(grpcx.ServerOptions{
		Addr: cfg.GRPCAddr, TLS: cfg.TLS, Log: log,
		Allowed:      grpcdelivery.AllowedCallers,
		Ready:        db.Ping,
		DrainTimeout: cfg.DrainTimeout(),
	})
	if err != nil {
		return err
	}
	bookingv1.RegisterBookingServiceServer(server.Registrar(), grpcdelivery.NewServer(bookings))
	m.Go("grpc server", server.Run)
	return nil
}
