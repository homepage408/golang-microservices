// Package config defines the settings of auth-service.
package config

import (
	"errors"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/postgres"
)

// Config holds all settings of auth-service.
type Config struct {
	config.Base
	DB    postgres.Config
	Kafka kafkax.Config
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	return errors.Join(c.Base.Validate(), c.DB.Validate(c.Env), c.Kafka.Validate(c.Env))
}

// Load reads the settings from the environment.
func Load() (Config, error) { return config.Load[Config]() }
