// Package container wires the dependencies of the gateway.
package container

import (
	"context"
	"log/slog"
	nethttp "net/http"

	"google.golang.org/grpc"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/jwtx"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/redisx"
	"github.com/homepage408/golang-microservices/services/gateway/internal/client"
	"github.com/homepage408/golang-microservices/services/gateway/internal/config"
	"github.com/homepage408/golang-microservices/services/gateway/internal/delivery/http"
	"github.com/homepage408/golang-microservices/services/gateway/internal/ratelimit"
)

// Build creates all dependencies and registers them with m. When it fails, the
// caller must close m to release what was already created.
func Build(cfg config.Config, log *slog.Logger, m *lifecycle.Manager) error {
	verifier, err := jwtx.NewVerifier(cfg.JWT.Keys(), cfg.JWT.Issuer, cfg.JWT.Audience)
	if err != nil {
		return err
	}

	redisx.SetLogger(log)
	redis := redisx.New(cfg.Redis)
	m.OnClose("redis", func(context.Context) error { return redis.Close() })

	authConn, err := client.NewAuth(cfg.AuthAddr, cfg.TLS)
	if err != nil {
		return err
	}
	m.OnClose("auth client", func(context.Context) error { return authConn.Close() })

	userConn, err := client.NewUser(cfg.UserAddr, cfg.TLS)
	if err != nil {
		return err
	}
	m.OnClose("user client", func(context.Context) error { return userConn.Close() })

	eventConn, err := client.NewEvent(cfg.EventAddr, cfg.TLS)
	if err != nil {
		return err
	}
	m.OnClose("event client", func(context.Context) error { return eventConn.Close() })

	bookingConn, err := client.NewBooking(cfg.BookingAddr, cfg.TLS)
	if err != nil {
		return err
	}
	m.OnClose("booking client", func(context.Context) error { return bookingConn.Close() })

	paymentConn, err := client.NewPayment(cfg.PaymentAddr, cfg.TLS)
	if err != nil {
		return err
	}
	m.OnClose("payment client", func(context.Context) error { return paymentConn.Close() })

	readiness := http.NewReadiness(map[string]grpc.ClientConnInterface{
		"auth": authConn, "user": userConn, "event": eventConn, "booking": bookingConn, "payment": paymentConn,
	})
	router, err := http.NewRouter(http.Options{
		Log:            log,
		AllowedOrigins: cfg.AllowedOrigins,
		TrustedProxies: cfg.TrustedProxies,
		Auth:           authv1.NewAuthServiceClient(authConn),
		User:           userv1.NewUserServiceClient(userConn),
		Event:          eventv1.NewEventServiceClient(eventConn),
		Booking:        bookingv1.NewBookingServiceClient(bookingConn),
		Payment:        paymentv1.NewPaymentServiceClient(paymentConn),
		Verifier:       verifier,
		Limiter:        ratelimit.New(redis, log),
		Cookies: http.CookieOptions{
			Secure: cfg.Cookie.Secure, SameSite: nethttp.SameSite(cfg.Cookie.SameSite), Domain: cfg.Cookie.Domain,
		},
		Readiness: readiness,
	})
	if err != nil {
		return err
	}
	m.Go("http server", http.NewServer(cfg.HTTPAddr, router, readiness, cfg.DrainTimeout()).Run)
	return nil
}
