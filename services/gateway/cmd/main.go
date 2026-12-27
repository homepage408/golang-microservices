// Command gateway serves the public REST API and forwards requests over gRPC.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/homepage408/golang-microservices/pkg/buildinfo"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/services/gateway/internal/config"
	"github.com/homepage408/golang-microservices/services/gateway/internal/container"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logger.New(os.Stdout, cfg.LogLevel, "gateway", string(cfg.Env))
	build := buildinfo.Get()
	log.Info("starting", "version", build.Version, "commit", build.Commit)

	m := lifecycle.New(log, cfg.ShutdownTimeout)
	//nolint:contextcheck // HTTP handlers use the context of their own request
	if err := container.Build(cfg, log, m); err != nil {
		closeCtx, cancel := context.WithTimeout(ctx, cfg.ShutdownTimeout)
		defer cancel()
		return errors.Join(err, m.Close(closeCtx))
	}
	return m.Run(ctx)
}
