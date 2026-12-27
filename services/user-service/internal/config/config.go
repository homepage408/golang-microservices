// Package config defines the settings of user-service.
package config

import (
	"errors"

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
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	return errors.Join(c.Base.Validate(), c.TLS.Validate(c.Env), c.DB.Validate(c.Env), c.Redis.Validate(c.Env), c.Kafka.Validate(c.Env))
}

// Load reads the settings from the environment.
func Load() (Config, error) { return config.Load[Config]() }
