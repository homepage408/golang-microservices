// Package config defines the settings of auth-service.
package config

import (
	"errors"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/postgres"
)

// Config holds all settings of auth-service.
type Config struct {
	config.Base
	GRPCAddr string `env:"GRPC_ADDR" envDefault:":50051"`
	TLS      grpcx.TLSConfig
	DB       postgres.Config
	Kafka    kafkax.Config
	JWT      JWT
	// RefreshTTL is how long a session survives without a refresh, FamilyTTL
	// the longest it can last.
	RefreshTTL time.Duration `env:"REFRESH_TOKEN_TTL" envDefault:"168h"`
	FamilyTTL  time.Duration `env:"REFRESH_FAMILY_TTL" envDefault:"720h"`
	// Argon2MaxConcurrency times 19 MiB is the memory needed for passwords.
	Argon2MaxConcurrency int `env:"ARGON2_MAX_CONCURRENCY" envDefault:"8"`
}

// JWT configures the access tokens. The gateway must use the same issuer and
// audience.
type JWT struct {
	Issuer     string        `env:"JWT_ISSUER,required,notEmpty"`
	Audience   string        `env:"JWT_AUDIENCE,required,notEmpty"`
	KeyID      string        `env:"JWT_KEY_ID,required,notEmpty"`
	PrivateKey config.Secret `env:"JWT_PRIVATE_KEY_BASE64,required,notEmpty"`
	TTL        time.Duration `env:"ACCESS_TOKEN_TTL" envDefault:"15m"`
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	var errs []error
	if c.JWT.TTL <= 0 || c.JWT.TTL > time.Hour {
		errs = append(errs, errors.New("ACCESS_TOKEN_TTL must be between 0 and 1h, because access tokens cannot be revoked"))
	}
	if c.RefreshTTL <= 0 || c.FamilyTTL < c.RefreshTTL {
		errs = append(errs, errors.New("REFRESH_TOKEN_TTL must be positive and at most REFRESH_FAMILY_TTL"))
	}
	if c.Argon2MaxConcurrency < 1 {
		errs = append(errs, errors.New("ARGON2_MAX_CONCURRENCY must be at least 1"))
	}
	return errors.Join(errors.Join(errs...), c.Base.Validate(), c.TLS.Validate(c.Env), c.DB.Validate(c.Env), c.Kafka.Validate(c.Env))
}

// Load reads the settings from the environment.
func Load() (Config, error) { return config.Load[Config]() }
