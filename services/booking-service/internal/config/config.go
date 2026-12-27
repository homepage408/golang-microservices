// Package config defines the settings of booking-service.
package config

import (
	"errors"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/postgres"
)

// Config holds all settings of booking-service.
type Config struct {
	config.Base
	GRPCAddr string `env:"GRPC_ADDR" envDefault:":50054"`
	TLS      grpcx.TLSConfig
	DB       postgres.Config
	Kafka    kafkax.Config
	// HoldTTL is how long tickets are held for a booking that is not paid.
	HoldTTL time.Duration `env:"BOOKING_HOLD_TTL" envDefault:"10m"`
	// ExpiryInterval is how often such bookings are looked for.
	ExpiryInterval time.Duration `env:"BOOKING_EXPIRY_INTERVAL" envDefault:"10s"`
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	errs := []error{c.Base.Validate(), c.TLS.Validate(c.Env), c.DB.Validate(c.Env), c.Kafka.Validate(c.Env)}
	if c.HoldTTL < time.Minute {
		errs = append(errs, errors.New("BOOKING_HOLD_TTL must be at least 1m"))
	}
	if c.ExpiryInterval < time.Second {
		errs = append(errs, errors.New("BOOKING_EXPIRY_INTERVAL must be at least 1s"))
	}
	return errors.Join(errs...)
}

// Load reads the settings from the environment.
func Load() (Config, error) { return config.Load[Config]() }
