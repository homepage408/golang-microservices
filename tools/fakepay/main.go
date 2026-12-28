// Command fakepay is a payment provider for development and tests. No real
// money is involved.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/lifecycle"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/tools/fakepay/server"
)

type fakepayConfig struct {
	config.Base
	Addr          string        `env:"FAKEPAY_ADDR" envDefault:"127.0.0.1:18090"`
	WebhookURL    string        `env:"FAKEPAY_WEBHOOK_URL,required,notEmpty"`
	LateBy        time.Duration `env:"FAKEPAY_LATE_BY" envDefault:"30s"`
	APIKey        config.Secret `env:"PAYMENT_API_KEY,required,notEmpty"`
	WebhookSecret config.Secret `env:"PAYMENT_WEBHOOK_SECRET,required,notEmpty"`
}

func (c fakepayConfig) Validate() error {
	errs := []error{c.Base.Validate()}
	// Anyone who reaches it can "pay" for a booking.
	if !c.Env.IsLocal() {
		errs = append(errs, errors.New("fakepay only runs with ENV=local"))
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		errs = append(errs, errors.New("FAKEPAY_ADDR must be a loopback address"))
	}
	return errors.Join(errs...)
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "fakepay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load[fakepayConfig]()
	if err != nil {
		return err
	}
	log := logger.New(os.Stdout, cfg.LogLevel, "fakepay", string(cfg.Env))
	srv := &http.Server{
		Addr: cfg.Addr, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		Handler: server.New(server.Options{
			PublicURL: "http://" + cfg.Addr, WebhookURL: cfg.WebhookURL, APIKey: cfg.APIKey, WebhookSecret: cfg.WebhookSecret,
			LateBy: cfg.LateBy, Log: log,
		}),
	}
	m := lifecycle.New(log, cfg.ShutdownTimeout)
	m.OnClose("http server", srv.Shutdown)
	m.Go("http server", func(ctx context.Context) error {
		served := make(chan error, 1)
		go func() { served <- srv.ListenAndServe() }()
		select {
		case err := <-served:
			return err
		case <-ctx.Done():
			return nil
		}
	})
	return m.Run(ctx)
}
