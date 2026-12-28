// Package container wires the dependencies of payment-service.
package container

import (
	"context"
	"log/slog"
	"time"

	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/jobs"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/config"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/delivery/consumer"
	grpcdelivery "github.com/homepage408/golang-microservices/services/payment-service/internal/delivery/grpc"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/infrastructure/bookingclient"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/infrastructure/provider/fake"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/usecase"
)

const (
	serviceName          = "payment-service"
	optionalCheckTimeout = 3 * time.Second
	cleanupInterval      = 24 * time.Hour
	refundInterval       = 5 * time.Second
	// problemInterval together with the age of a problem stays below the 20
	// minutes that the PRD allows for noticing it.
	problemInterval = 4 * time.Minute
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
	// Payments are accepted without Kafka, so this is only a warning.
	checkCtx, cancel := context.WithTimeout(ctx, optionalCheckTimeout)
	defer cancel()
	if err := producer.Ping(checkCtx); err != nil {
		log.Warn("kafka is not reachable yet", "error", err)
	}

	bookingConn, err := bookingclient.Dial(cfg.BookingAddr, cfg.TLS)
	if err != nil {
		return err
	}
	m.OnClose("booking client", func(context.Context) error { return bookingConn.Close() })

	provider := fake.New(fake.Options{
		BaseURL: cfg.Provider.BaseURL, APIKey: cfg.Provider.APIKey, WebhookSecret: cfg.Provider.WebhookSecret,
		CheckoutHosts: cfg.Provider.CheckoutHosts, AllowHTTP: cfg.Env.IsLocal(),
	})
	payments := usecase.New(repository.NewPayments(db), provider, bookingclient.New(bookingConn), log)

	for topic, handler := range map[string]kafkax.Handler{
		events.BookingConfirmed:       consumer.BookingConfirmed(payments),
		events.BookingPaymentRejected: consumer.BookingPaymentRejected(payments),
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
	m.Go("refunds", jobs.Every(log, "send refunds", refundInterval, payments.RefundDue))
	m.Go("reconciliation", jobs.Every(log, "reconcile payments", cfg.ReconcileInterval, payments.Reconcile))
	m.Go("check of payments", jobs.Every(log, "check payments", problemInterval, payments.CheckProblems))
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
	paymentv1.RegisterPaymentServiceServer(server.Registrar(), grpcdelivery.NewServer(payments))
	m.Go("grpc server", server.Run)
	return nil
}
