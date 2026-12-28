package config

import (
	"strings"
	"testing"

	"github.com/homepage408/golang-microservices/pkg/config"
)

func TestProvider(t *testing.T) {
	t.Parallel()
	key := config.Secret(strings.Repeat("k", 32))
	valid := Provider{Name: "fake", BaseURL: "https://pay.example.com", CheckoutHosts: []string{"pay.example.com"}, APIKey: key, WebhookSecret: key}
	if err := valid.validate(config.Staging); err != nil {
		t.Error(err)
	}
	if err := valid.validate(config.Production); err == nil || !strings.Contains(err.Error(), "production") {
		t.Errorf("simulated payments in production: %v", err)
	}
	local := valid
	local.BaseURL = "http://127.0.0.1:18090"
	if err := local.validate(config.Local); err != nil {
		t.Error(err)
	}
	if err := local.validate(config.Staging); err == nil {
		t.Error("the API key would be sent without TLS")
	}
	short := valid
	short.WebhookSecret = "short"
	other := valid
	other.Name = "real"
	for name, p := range map[string]Provider{"short secret": short, "unknown provider": other} {
		if err := p.validate(config.Staging); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
