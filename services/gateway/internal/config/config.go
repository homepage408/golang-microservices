// Package config defines the settings of the gateway.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// Config holds all settings of the gateway.
type Config struct {
	config.Base
	HTTPAddr string `env:"HTTP_ADDR" envDefault:":8080"`
	AuthAddr string `env:"AUTH_GRPC_ADDR,required,notEmpty"`
	UserAddr string `env:"USER_GRPC_ADDR,required,notEmpty"`
	TLS      grpcx.TLSConfig
	// AllowedOrigins are the web frontends that may call the API.
	AllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS"`
	// TrustedProxies may set X-Forwarded-For. Empty trusts nobody.
	TrustedProxies []string `env:"TRUSTED_PROXIES"`
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	errs := []error{c.Base.Validate(), c.TLS.Validate(c.Env)}
	for _, origin := range c.AllowedOrigins {
		if err := validateOrigin(origin, c.Env); err != nil {
			errs = append(errs, fmt.Errorf("CORS_ALLOWED_ORIGINS: %q %w", origin, err))
		}
	}
	for _, proxy := range c.TrustedProxies {
		_, prefixErr := netip.ParsePrefix(proxy)
		_, addrErr := netip.ParseAddr(proxy)
		if prefixErr != nil && addrErr != nil {
			errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: %q is not an IP address or CIDR", proxy))
		}
	}
	return errors.Join(errs...)
}

// validateOrigin rejects wildcards and anything a browser would never send.
func validateOrigin(origin string, env config.Environment) error {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.Scheme+"://"+u.Host != origin || u.Hostname() == "*" {
		return errors.New("must look like https://app.example.com")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !env.IsLocal()) {
		return errors.New("must use https")
	}
	return nil
}

// Load reads the settings from the environment.
func Load() (Config, error) { return config.Load[Config]() }
