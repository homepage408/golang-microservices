// Package config loads typed configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/caarlos0/env/v11"
)

// Environment is the deployment environment a service runs in.
type Environment string

// Known environments. There is no default, so that a missing ENV can never
// silently select the relaxed local rules.
const (
	Local      Environment = "local"
	Staging    Environment = "staging"
	Production Environment = "production"
)

// UnmarshalText implements encoding.TextUnmarshaler.
func (e *Environment) UnmarshalText(text []byte) error {
	switch v := Environment(text); v {
	case Local, Staging, Production:
		*e = v
		return nil
	default:
		return fmt.Errorf("unknown environment %q", text)
	}
}

// IsLocal reports whether relaxed development settings are allowed.
func (e Environment) IsLocal() bool { return e == Local }

// Base holds the settings shared by all services.
type Base struct {
	Env             Environment   `env:"ENV,required,notEmpty"`
	LogLevel        slog.Level    `env:"LOG_LEVEL" envDefault:"info"`
	ShutdownTimeout time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"20s"`
}

// Validate implements Validator.
func (b Base) Validate() error {
	if b.ShutdownTimeout <= 0 {
		return errors.New("SHUTDOWN_TIMEOUT must be positive")
	}
	return nil
}

// DrainTimeout is the part of the shutdown reserved for running requests. The
// rest is left for closing connections.
func (b Base) DrainTimeout() time.Duration { return b.ShutdownTimeout * 3 / 4 }

// Validator is implemented by configurations with rules that go beyond single
// variables.
type Validator interface {
	Validate() error
}

// Load reads T from the environment. The returned error names every variable
// that is missing or malformed, not only the first one.
func Load[T Validator]() (T, error) {
	cfg, err := env.ParseAs[T]()
	if err != nil {
		var zero T
		return zero, fmt.Errorf("load config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		var zero T
		return zero, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}
