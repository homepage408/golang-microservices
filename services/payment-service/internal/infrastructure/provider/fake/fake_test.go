package fake

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
)

const reference = "01941f29-7c00-7000-8000-0000000000a1"

func answering(t *testing.T, status int, body string) (*Provider, *http.Request) {
	t.Helper()
	got := &http.Request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = *r
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return New(Options{BaseURL: srv.URL + "/", APIKey: "the-key", CheckoutHosts: []string{"pay.example.com"}}), got
}

func TestCheckoutURL(t *testing.T) {
	t.Parallel()
	for url, ok := range map[string]bool{
		"https://pay.example.com/x":              true,
		"http://pay.example.com/x":               false,
		"https://evil.example.com/x":             false,
		"https://pay.example.com.evil.example/x": false,
		"https://pay.example.com@evil.example/x": false,
		"https://user@pay.example.com/x":         false,
		"https://pay.example.com:444/x":          false,
		"javascript:alert(1)//pay.example.com":   false,
		"":                                       false,
	} {
		p, got := answering(t, 201, `{"id":"ch_1","reference":"`+reference+`","checkout_url":"`+url+`"}`)
		c, err := p.CreateCharge(t.Context(), domain.Payment{ID: reference, Amount: 1, Currency: "IDR"})
		if (err == nil) != ok || (ok && c.CheckoutURL != url) {
			t.Errorf("%q: %+v, %v", url, c, err)
		}
		if got.Header.Get("Idempotency-Key") != reference || got.Header.Get("Authorization") != "Bearer the-key" {
			t.Errorf("headers = %v", got.Header)
		}
	}
}

func TestStrangeAnswers(t *testing.T) {
	t.Parallel()
	for name, a := range map[string]struct {
		status int
		body   string
	}{
		"other charge":        {200, `{"id":"ch_1","reference":"x","status":"paid","received_amount":1,"received_currency":"IDR"}`},
		"paid without amount": {200, `{"id":"ch_1","reference":"` + reference + `","status":"paid"}`},
		"no JSON":             {200, `<html>`},
		"redirect":            {302, `{"reference":"` + reference + `","status":"paid","received_amount":1,"received_currency":"IDR"}`},
		"error":               {500, `secret details`},
	} {
		p, _ := answering(t, a.status, a.body)
		if r, err := p.GetCharge(t.Context(), reference); err == nil || strings.Contains(err.Error(), "secret details") {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	p, _ := answering(t, 200, `{"id":"ch_1","reference":"`+reference+`","status":"on_hold"}`)
	if r, err := p.GetCharge(t.Context(), reference); err != nil || r.Outcome != domain.OutcomeUnknown {
		t.Errorf("unknown status: %+v, %v", r, err)
	}
	for _, status := range []string{"processing", "failed", ""} {
		p, _ := answering(t, 200, `{"status":"`+status+`"}`)
		if err := p.Refund(t.Context(), domain.Payment{ID: reference}); err == nil {
			t.Errorf("refund with status %q counts as done", status)
		}
	}
}
