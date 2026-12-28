// Command payment-service collects payments and sends money back when a booking
// cannot be confirmed.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/homepage408/golang-microservices/pkg/buildinfo"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/config"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/container"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "payment-service:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logger.New(os.Stdout, cfg.LogLevel, "payment-service", string(cfg.Env))
	build := buildinfo.Get()
	log.Info("starting", "version", build.Version, "commit", build.Commit)

	m := lifecycle.New(log, cfg.ShutdownTimeout)
	if err := container.Build(ctx, cfg, log, m); err != nil {
		closeCtx, cancel := context.WithTimeout(ctx, cfg.ShutdownTimeout)
		defer cancel()
		return errors.Join(err, m.Close(closeCtx))
	}
	return m.Run(ctx)
}
