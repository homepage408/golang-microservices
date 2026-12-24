// Package postgres opens the PostgreSQL connection pool of a service.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/pkg/config"
)

const connectTimeout = 5 * time.Second

// Config holds the connection and pool settings. See
// docs/pre-coding/07-infrastruktur.md for how the pool size is chosen.
type Config struct {
	Host     string        `env:"DB_HOST,required,notEmpty"`
	Port     uint16        `env:"DB_PORT" envDefault:"5432"`
	Name     string        `env:"DB_NAME,required,notEmpty"`
	User     string        `env:"DB_USER,required,notEmpty"`
	Password config.Secret `env:"DB_PASSWORD,required,notEmpty"`
	SSLMode  string        `env:"DB_SSLMODE" envDefault:"verify-full"`

	MaxConns              int32         `env:"DB_MAX_CONNS" envDefault:"10"`
	MinConns              int32         `env:"DB_MIN_CONNS" envDefault:"2"`
	MaxConnLifetime       time.Duration `env:"DB_CONN_MAX_LIFETIME" envDefault:"30m"`
	MaxConnLifetimeJitter time.Duration `env:"DB_CONN_MAX_LIFETIME_JITTER" envDefault:"5m"`
	MaxConnIdleTime       time.Duration `env:"DB_CONN_MAX_IDLE_TIME" envDefault:"5m"`
	HealthCheckPeriod     time.Duration `env:"DB_HEALTH_CHECK_PERIOD" envDefault:"1m"`
}

// Validate checks the settings for the given environment. Outside local, the
// server certificate must be verified.
func (c Config) Validate(env config.Environment) error {
	var errs []error
	if !slices.Contains([]string{"disable", "require", "verify-ca", "verify-full"}, c.SSLMode) {
		errs = append(errs, fmt.Errorf("DB_SSLMODE %q is not supported", c.SSLMode))
	} else if !env.IsLocal() && c.SSLMode != "verify-ca" && c.SSLMode != "verify-full" {
		errs = append(errs, fmt.Errorf("DB_SSLMODE must be verify-ca or verify-full when ENV=%s", env))
	}
	if c.MaxConns < 1 {
		errs = append(errs, errors.New("DB_MAX_CONNS must be at least 1"))
	}
	if c.MinConns < 0 || c.MinConns > c.MaxConns {
		errs = append(errs, errors.New("DB_MIN_CONNS must be between 0 and DB_MAX_CONNS"))
	}
	if c.MaxConnLifetime <= 0 || c.MaxConnIdleTime <= 0 || c.HealthCheckPeriod <= 0 || c.MaxConnLifetimeJitter < 0 {
		errs = append(errs, errors.New("DB_CONN_* and DB_HEALTH_CHECK_PERIOD must be positive"))
	}
	return errors.Join(errs...)
}

// PoolConfig translates the settings for pgxpool.
func (c Config) PoolConfig() (*pgxpool.Config, error) {
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.User, c.Password.Reveal()),
		Host:     net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port))),
		Path:     "/" + c.Name,
		RawQuery: url.Values{"sslmode": {c.SSLMode}}.Encode(),
	}
	pool, err := pgxpool.ParseConfig(dsn.String())
	if err != nil {
		return nil, fmt.Errorf("parse database config: %w", err)
	}
	pool.ConnConfig.ConnectTimeout = connectTimeout
	pool.MaxConns = c.MaxConns
	pool.MinConns = c.MinConns
	pool.MaxConnLifetime = c.MaxConnLifetime
	pool.MaxConnLifetimeJitter = c.MaxConnLifetimeJitter
	pool.MaxConnIdleTime = c.MaxConnIdleTime
	pool.HealthCheckPeriod = c.HealthCheckPeriod
	return pool, nil
}

// Open creates the pool and verifies that the database is reachable. The
// caller must close the pool.
func Open(ctx context.Context, c Config) (*pgxpool.Pool, error) {
	poolConfig, err := c.PoolConfig()
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to database %s: %w", c.Name, err)
	}
	return pool, nil
}
