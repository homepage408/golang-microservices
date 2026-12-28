// Package config defines the settings of payment-service.
package config

import (
	"errors"
	"net/url"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/postgres"
)

const minSecretLength = 32

// Config holds all settings of payment-service.
type Config struct {
	config.Base
	GRPCAddr    string `env:"GRPC_ADDR" envDefault:":50055"`
	BookingAddr string `env:"BOOKING_GRPC_ADDR,required,notEmpty"`
	TLS         grpcx.TLSConfig
	DB          postgres.Config
	Kafka       kafkax.Config
	Provider    Provider
	// ReconcileInterval is how often the provider is asked about open payments.
	ReconcileInterval time.Duration `env:"PAYMENT_RECONCILE_INTERVAL" envDefault:"1m"`
}

// Provider holds the settings of the payment provider.
type Provider struct {
	Name    string `env:"PAYMENT_PROVIDER,required,notEmpty"`
	BaseURL string `env:"PAYMENT_BASE_URL,required,notEmpty"`
	// CheckoutHosts are the hosts that users may be sent to.
	CheckoutHosts []string      `env:"PAYMENT_CHECKOUT_HOSTS,required,notEmpty"`
	APIKey        config.Secret `env:"PAYMENT_API_KEY,required,notEmpty"`
	WebhookSecret config.Secret `env:"PAYMENT_WEBHOOK_SECRET,required,notEmpty"`
}

func (p Provider) validate(env config.Environment) error {
	var errs []error
	if p.Name != "fake" {
		errs = append(errs, errors.New(`PAYMENT_PROVIDER must be "fake", there is no other provider yet`))
	}
	if env == config.Production {
		errs = append(errs, errors.New("the simulated payment provider must not be used with ENV=production"))
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && (u.Scheme != "http" || !env.IsLocal())) {
		errs = append(errs, errors.New("PAYMENT_BASE_URL must be an https URL, or http with ENV=local"))
	}
	if len(p.APIKey) < minSecretLength || len(p.WebhookSecret) < minSecretLength {
		errs = append(errs, errors.New("PAYMENT_API_KEY and PAYMENT_WEBHOOK_SECRET must have at least 32 characters"))
	}
	return errors.Join(errs...)
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	errs := []error{c.Base.Validate(), c.TLS.Validate(c.Env), c.DB.Validate(c.Env), c.Kafka.Validate(c.Env), c.Provider.validate(c.Env)}
	if c.ReconcileInterval < time.Second {
		errs = append(errs, errors.New("PAYMENT_RECONCILE_INTERVAL must be at least 1s"))
	}
	return errors.Join(errs...)
}

// Load reads the settings from the environment.
func Load() (Config, error) { return config.Load[Config]() }
