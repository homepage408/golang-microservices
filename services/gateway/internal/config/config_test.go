package config

import (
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
