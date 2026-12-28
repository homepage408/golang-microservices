// Package config defines the settings of the gateway.
package config

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/redisx"
)

// Config holds all settings of the gateway.
type Config struct {
	config.Base
	HTTPAddr    string `env:"HTTP_ADDR" envDefault:":8080"`
	AuthAddr    string `env:"AUTH_GRPC_ADDR,required,notEmpty"`
	UserAddr    string `env:"USER_GRPC_ADDR,required,notEmpty"`
	EventAddr   string `env:"EVENT_GRPC_ADDR,required,notEmpty"`
	BookingAddr string `env:"BOOKING_GRPC_ADDR,required,notEmpty"`
	PaymentAddr string `env:"PAYMENT_GRPC_ADDR,required,notEmpty"`
	TLS         grpcx.TLSConfig
	// AllowedOrigins are the web frontends that may call the API.
	AllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS"`
	// TrustedProxies may set X-Forwarded-For. Empty trusts nobody.
	TrustedProxies []string `env:"TRUSTED_PROXIES"`
	Redis          redisx.Config
	JWT            JWT
	Cookie         Cookie
}

// JWT configures how access tokens are verified. The previous key is only set
// while keys are being rotated.
type JWT struct {
	Issuer            string `env:"JWT_ISSUER,required,notEmpty"`
	Audience          string `env:"JWT_AUDIENCE,required,notEmpty"`
	KeyID             string `env:"JWT_KEY_ID,required,notEmpty"`
	PublicKey         string `env:"JWT_PUBLIC_KEY_BASE64,required,notEmpty"`
	PreviousKeyID     string `env:"JWT_PREVIOUS_KEY_ID"`
	PreviousPublicKey string `env:"JWT_PREVIOUS_PUBLIC_KEY_BASE64"`
}

// Keys returns the accepted public keys by ID.
func (j JWT) Keys() map[string]string {
	keys := map[string]string{j.KeyID: j.PublicKey}
	if j.PreviousKeyID != "" {
		keys[j.PreviousKeyID] = j.PreviousPublicKey
	}
	return keys
}

func (j JWT) validate() error {
	if (j.PreviousKeyID == "") != (j.PreviousPublicKey == "") || j.PreviousKeyID == j.KeyID {
		return errors.New("JWT_PREVIOUS_KEY_ID and JWT_PREVIOUS_PUBLIC_KEY_BASE64 must be set together, with an ID other than JWT_KEY_ID")
	}
	return nil
}

// Cookie configures the refresh token cookie.
type Cookie struct {
	Secure   bool     `env:"COOKIE_SECURE" envDefault:"true"`
	SameSite SameSite `env:"COOKIE_SAMESITE" envDefault:"Lax"`
	Domain   string   `env:"COOKIE_DOMAIN"`
}

func (c Cookie) validate(env config.Environment) error {
	if !c.Secure && !env.IsLocal() {
		return fmt.Errorf("COOKIE_SECURE must be true when ENV=%s", env)
	}
	if !c.Secure && http.SameSite(c.SameSite) == http.SameSiteNoneMode {
		return errors.New("COOKIE_SAMESITE=None needs COOKIE_SECURE=true")
	}
	return nil
}

// SameSite is http.SameSite, read from its name.
type SameSite http.SameSite

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *SameSite) UnmarshalText(text []byte) error {
	switch string(text) {
	case "Lax":
		*s = SameSite(http.SameSiteLaxMode)
	case "Strict":
		*s = SameSite(http.SameSiteStrictMode)
	case "None":
		*s = SameSite(http.SameSiteNoneMode)
	default:
		return fmt.Errorf("unknown value %q, use Lax, Strict or None", text)
	}
	return nil
}

// Validate implements config.Validator.
func (c Config) Validate() error {
	errs := []error{c.Base.Validate(), c.TLS.Validate(c.Env), c.Redis.Validate(c.Env), c.JWT.validate(), c.Cookie.validate(c.Env)}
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
