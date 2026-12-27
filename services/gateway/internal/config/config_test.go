package config

import (
	"net/http"
	"testing"

	"github.com/homepage408/golang-microservices/pkg/config"
)

func TestValidateOrigin(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		origin string
		env    config.Environment
		valid  bool
	}{
		{"https://app.example.com", config.Production, true},
		{"https://app.example.com:8443", config.Production, true},
		{"http://localhost:3000", config.Local, true},
		{"http://app.example.com", config.Production, false},
		{"*", config.Local, false},
		{"https://*", config.Local, false},
		{"https://app.example.com/", config.Production, false},
		{"https://app.example.com/path", config.Production, false},
		{"https://user@app.example.com", config.Production, false},
		{"app.example.com", config.Production, false},
		{"null", config.Local, false},
		{"", config.Local, false},
		{"ftp://app.example.com", config.Local, false},
	} {
		if err := validateOrigin(tt.origin, tt.env); (err == nil) != tt.valid {
			t.Errorf("validateOrigin(%q, %s) = %v, want valid = %v", tt.origin, tt.env, err, tt.valid)
		}
	}
}

func TestCookieSettings(t *testing.T) {
	t.Parallel()
	const none = SameSite(http.SameSiteNoneMode)
	for _, tt := range []struct {
		env    config.Environment
		cookie Cookie
		ok     bool
	}{
		{"local", Cookie{Secure: false}, true},
		{"local", Cookie{Secure: false, SameSite: none}, false},
		{"staging", Cookie{Secure: false}, false},
		{"production", Cookie{Secure: false}, false},
		{"production", Cookie{Secure: true, SameSite: none}, true},
	} {
		if err := tt.cookie.validate(tt.env); (err == nil) != tt.ok {
			t.Errorf("%s %+v: %v", tt.env, tt.cookie, err)
		}
	}
	var s SameSite
	if err := s.UnmarshalText([]byte("lax")); err == nil {
		t.Error("an unknown SameSite value was accepted")
	}
}

func TestPreviousJWTKey(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		jwt JWT
		ok  bool
	}{
		"one key":     {JWT{KeyID: "a", PublicKey: "x"}, true},
		"two keys":    {JWT{KeyID: "b", PublicKey: "y", PreviousKeyID: "a", PreviousPublicKey: "x"}, true},
		"missing key": {JWT{KeyID: "b", PublicKey: "y", PreviousKeyID: "a"}, false},
		"missing ID":  {JWT{KeyID: "b", PublicKey: "y", PreviousPublicKey: "x"}, false},
		"same ID":     {JWT{KeyID: "a", PublicKey: "y", PreviousKeyID: "a", PreviousPublicKey: "x"}, false},
	} {
		if err := tt.jwt.validate(); (err == nil) != tt.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if keys := (JWT{KeyID: "b", PreviousKeyID: "a"}).Keys(); len(keys) != 2 {
		t.Errorf("keys = %v", keys)
	}
}
