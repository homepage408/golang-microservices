// Package container wires the dependencies of the gateway.
package container

import (
	"context"
	"log/slog"

	"google.golang.org/grpc"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/services/gateway/internal/client"
	"github.com/homepage408/golang-microservices/services/gateway/internal/config"
	"github.com/homepage408/golang-microservices/services/gateway/internal/delivery/http"
)

// Build creates all dependencies and registers them with m. When it fails, the
// caller must close m to release what was already created.
func Build(cfg config.Config, log *slog.Logger, m *lifecycle.Manager) error {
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

	readiness := http.NewReadiness(map[string]grpc.ClientConnInterface{"auth": authConn, "user": userConn})
	router, err := http.NewRouter(http.Options{
		Log:            log,
		AllowedOrigins: cfg.AllowedOrigins,
		TrustedProxies: cfg.TrustedProxies,
		Auth:           authv1.NewAuthServiceClient(authConn),
		Readiness:      readiness,
	})
	if err != nil {
		return err
	}
	m.Go("http server", http.NewServer(cfg.HTTPAddr, router, readiness, cfg.DrainTimeout()).Run)
	return nil
}
