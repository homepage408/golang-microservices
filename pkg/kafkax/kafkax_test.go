package kafkax

import (
	"context"
	"testing"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
)

func TestValidate(t *testing.T) {
	t.Parallel()
	secure := Config{Brokers: []string{"k:9093"}, Username: "auth", Password: "x", TLS: true}
	tests := []struct {
		name   string
		env    config.Environment
		config Config
		valid  bool
	}{
		{"plain locally", config.Local, Config{Brokers: []string{"k:9092"}}, true},
		{"secure in production", config.Production, secure, true},
		{"no TLS in production", config.Production, Config{Username: "auth", Password: "x"}, false},
		{"no credentials in staging", config.Staging, Config{TLS: true}, false},
		{"username without password", config.Local, Config{Username: "auth"}, false},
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

func TestNewClientDoesNotNeedABroker(t *testing.T) {
	t.Parallel()
	// Port 1 on localhost refuses connections.
	client, err := NewClient(Config{Brokers: []string{"127.0.0.1:1"}}, "test")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := Ping(ctx, client); err == nil {
		t.Error("Ping() succeeded without a broker")
	}
}
