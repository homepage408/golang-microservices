// Package config defines the settings of user-service.
package config

import (
	"errors"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/pkg/redisx"
)

// Config holds all settings of user-service.
type Config struct {
	config.Base
	GRPCAddr string `env:"GRPC_ADDR" envDefault:":50052"`
	TLS      grpcx.TLSConfig
	DB       postgres.Config
	Redis    redisx.Config
	Kafka    kafkax.Config
	AuthAddr string        `env:"AUTH_GRPC_ADDR,required,notEmpty"`
	CacheTTL time.Duration `env:"PROFILE_CACHE_TTL" envDefault:"5m"`
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	if c.CacheTTL < time.Second {
		return errors.New("PROFILE_CACHE_TTL must be at least 1s")
	}
	return errors.Join(c.Base.Validate(), c.TLS.Validate(c.Env), c.DB.Validate(c.Env), c.Redis.Validate(c.Env), c.Kafka.Validate(c.Env))
}

// Load reads the settings from the environment.
func Load() (Config, error) { return config.Load[Config]() }
