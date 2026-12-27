package postgres

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
)

func validConfig() Config {
	return Config{
		Host: "db.internal", Port: 5433, Name: "auth_db", User: "auth_app",
		Password: "p@ss/w:rd?#%", SSLMode: "verify-full",
		MaxConns: 10, MinConns: 2,
		MaxConnLifetime: 30 * time.Minute, MaxConnLifetimeJitter: 5 * time.Minute,
		MaxConnIdleTime: 5 * time.Minute, HealthCheckPeriod: time.Minute,
	}
}

func TestPoolConfig(t *testing.T) {
	t.Parallel()
	c := validConfig()
	c.SSLMode = "disable"

	got, err := c.PoolConfig()
	if err != nil {
		t.Fatalf("PoolConfig() error = %v", err)
	}
	conn := got.ConnConfig
	if conn.Host != c.Host || conn.Port != c.Port || conn.Database != c.Name || conn.User != c.User {
		t.Errorf("connection = %s:%d/%s as %s", conn.Host, conn.Port, conn.Database, conn.User)
	}
	if conn.Password != c.Password.Reveal() {
		t.Error("password with special characters was not preserved")
	}
	if got.MaxConns != 10 || got.MinConns != 2 || got.MaxConnLifetimeJitter != 5*time.Minute {
		t.Errorf("pool settings were not applied: %+v", got)
	}
}

func TestPoolConfigErrorHidesPassword(t *testing.T) {
	t.Parallel()
	c := validConfig()
	c.SSLMode = "bogus"

	_, err := c.PoolConfig()
	if err == nil {
		t.Fatal("PoolConfig() accepted an unknown sslmode")
	}
	if msg := fmt.Sprintf("%v %+v", err, c); strings.Contains(msg, "w:rd") || strings.Contains(msg, "p%40ss") {
		t.Errorf("password leaked: %s", msg)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		env    config.Environment
		change func(*Config)
		want   string
	}{
		{"valid in production", config.Production, func(*Config) {}, ""},
		{"no TLS locally", config.Local, func(c *Config) { c.SSLMode = "disable" }, ""},
		{"no TLS in production", config.Production, func(c *Config) { c.SSLMode = "disable" }, "DB_SSLMODE"},
		{"unverified TLS in staging", config.Staging, func(c *Config) { c.SSLMode = "require" }, "DB_SSLMODE"},
		{"unknown TLS mode", config.Local, func(c *Config) { c.SSLMode = "prefer" }, "DB_SSLMODE"},
		{"no connections", config.Local, func(c *Config) { c.MaxConns = 0 }, "DB_MAX_CONNS"},
		{"min above max", config.Local, func(c *Config) { c.MinConns = 11 }, "DB_MIN_CONNS"},
		{"zero lifetime", config.Local, func(c *Config) { c.MaxConnLifetime = 0 }, "DB_CONN_"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := validConfig()
			tt.change(&c)
			err := c.Validate(tt.env)
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("Validate() error = %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("Validate() error = %v, want it to mention %s", err, tt.want)
			}
		})
	}
}
