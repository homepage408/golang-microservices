package redisx

import (
	"testing"

	"github.com/homepage408/golang-microservices/pkg/config"
)

func TestValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		env    config.Environment
		config Config
		valid  bool
	}{
		{"plain locally", config.Local, Config{PoolSize: 10, MinIdleConns: 3}, true},
		{"TLS in production", config.Production, Config{TLS: true, PoolSize: 10}, true},
		{"plain in production", config.Production, Config{PoolSize: 10}, false},
		{"no pool", config.Local, Config{}, false},
		{"negative database", config.Local, Config{PoolSize: 10, DB: -1}, false},
		{"idle above pool size", config.Local, Config{PoolSize: 1, MinIdleConns: 2}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := tt.config.Validate(tt.env); (err == nil) != tt.valid {
				t.Errorf("Validate() error = %v, want valid = %v", err, tt.valid)
			}
		})
	}
}
