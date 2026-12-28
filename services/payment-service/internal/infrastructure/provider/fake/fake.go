// Package fake connects to tools/fakepay, a payment provider without real
// money.
package fake

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/requestid"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/usecase"
)

// Name of the provider in the database and in the webhook URL.
const Name = "fake"

const (
	// callTimeout fits into the 10 seconds that the gateway allows for
	// CreatePayment, and into the lease of a refund.
	callTimeout     = 6 * time.Second
	maxResponse     = 1 << 20
	signatureMaxAge = 5 * time.Minute
)

// Options configures a Provider.
type Options struct {
	BaseURL       string
	APIKey        config.Secret
	WebhookSecret config.Secret
	// CheckoutHosts are the hosts that users may be sent to.
	CheckoutHosts []string
	// AllowHTTP permits checkout pages without TLS, only for local use.
	AllowHTTP bool
}

// Provider implements usecase.PaymentProvider.
type Provider struct {
	opts Options
	http *http.Client
}

// New returns a provider.
func New(opts Options) *Provider {
	opts.BaseURL = strings.TrimSuffix(opts.BaseURL, "/")
	return &Provider{opts, &http.Client{
		Timeout: callTimeout,
		// A redirect could send the API key to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Name implements usecase.PaymentProvider.
func (p *Provider) Name() string { return Name }

type charge struct {
	ID               string `json:"id"`
	Reference        string `json:"reference"`
	Status           string `json:"status"`
	CheckoutURL      string `json:"checkout_url"`
	ReceivedAmount   int64  `json:"received_amount"`
	ReceivedCurrency string `json:"received_currency"`
}

// CreateCharge implements usecase.PaymentProvider.
func (p *Provider) CreateCharge(ctx context.Context, payment domain.Payment) (usecase.Charge, error) {
	var c charge
	err := p.call(ctx, http.MethodPost, "/v1/charges", payment.ID, map[string]any{
		"reference": payment.ID, "amount": payment.Amount, "currency": payment.Currency, "expires_at": payment.ExpiresAt,
	}, &c)
	if err != nil {
		return usecase.Charge{}, err
	}
	if c.ID == "" || c.Reference != payment.ID {
		return usecase.Charge{}, errors.New("provider returned another charge")
	}
	if err := p.checkCheckoutURL(c.CheckoutURL); err != nil {
		return usecase.Charge{}, err
	}
	return usecase.Charge{Ref: c.ID, CheckoutURL: c.CheckoutURL}, nil
}

// checkCheckoutURL keeps a wrong answer from sending users to another site.
func (p *Provider) checkCheckoutURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && (u.Scheme != "http" || !p.opts.AllowHTTP)) || !slices.Contains(p.opts.CheckoutHosts, u.Host) {
		return errors.New("provider returned a checkout URL that is not allowed")
	}
	return nil
}

// GetCharge implements usecase.PaymentProvider.
func (p *Provider) GetCharge(ctx context.Context, paymentID string) (domain.Result, error) {
	var c charge
	if err := p.call(ctx, http.MethodGet, "/v1/charges/"+url.PathEscape(paymentID), "", nil, &c); err != nil {
		return domain.Result{}, err
	}
	if c.Reference != paymentID {
		return domain.Result{}, errors.New("provider returned another charge")
	}
	r := domain.Result{ProviderRef: c.ID}
	switch c.Status {
	case "pending":
		r.Outcome = domain.OutcomeOpen
	case "paid":
		if c.ReceivedAmount < 1 || c.ReceivedCurrency == "" {
			return domain.Result{}, errors.New("provider reports a payment without an amount")
		}
		r.Outcome, r.Received = domain.OutcomePaid, domain.Money{Amount: c.ReceivedAmount, Currency: c.ReceivedCurrency}
	case "failed":
		r.Outcome = domain.OutcomeFailed
	case "expired":
		r.Outcome = domain.OutcomeExpired
	}
	return r, nil
}

// Refund implements usecase.PaymentProvider.
func (p *Provider) Refund(ctx context.Context, payment domain.Payment) error {
	var r struct {
		Status string `json:"status"`
	}
	err := p.call(ctx, http.MethodPost, "/v1/refunds", payment.ID, map[string]any{
		"reference": payment.ID, "amount": payment.Received.Amount, "currency": payment.Received.Currency,
	}, &r)
	switch {
	case err != nil:
		return err
	case r.Status == "processing":
		return usecase.ErrRefundProcessing
	case r.Status != "succeeded":
		return fmt.Errorf("provider answered with refund status %q", r.Status)
	}
	return nil
}

// call sends a JSON request. Errors never contain the answer, because it is
// not under our control.
func (p *Provider) call(ctx context.Context, method, path, idempotencyKey string, body, into any) error {
	var payload io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.opts.BaseURL+path, payload)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.opts.APIKey.Reveal())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if id := requestid.FromContext(ctx); id != "" {
		req.Header.Set("X-Request-ID", id)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("call provider: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	switch {
	case err != nil:
		return fmt.Errorf("read answer of provider: %w", err)
	case method == http.MethodGet && resp.StatusCode == http.StatusNotFound:
		// Only an answer of the API itself counts. A proxy or a wrong URL can
		// answer with 404 too, and would end payments that are open.
		var answer struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &answer) == nil && answer.Error == "charge_not_found" {
			return usecase.ErrUnknownCharge
		}
		fallthrough
	case resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated:
		return fmt.Errorf("provider answered with status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return errors.New("provider answered with invalid JSON")
	}
	return nil
}

type webhook struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	ChargeID  string `json:"charge_id"`
	Reference string `json:"reference"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
}

// VerifyWebhook implements usecase.PaymentProvider.
func (p *Provider) VerifyWebhook(timestamp, signature string, body []byte) (usecase.WebhookEvent, error) {
	given, err := hex.DecodeString(signature)
	if err != nil || !hmac.Equal(given, sign(p.opts.WebhookSecret, timestamp, body)) {
		return usecase.WebhookEvent{}, usecase.ErrInvalidSignature
	}
	// Checked after the signature, which covers it. An old message could have
	// been recorded by somebody else.
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || time.Since(time.Unix(seconds, 0)).Abs() > signatureMaxAge {
		return usecase.WebhookEvent{}, usecase.ErrInvalidSignature
	}

	var w webhook
	if err := json.Unmarshal(body, &w); err != nil {
		return usecase.WebhookEvent{}, fmt.Errorf("%w: not the expected JSON", usecase.ErrMalformed)
	}
	reference, err := uuid.Parse(w.Reference)
	if err != nil || w.ID == "" {
		return usecase.WebhookEvent{}, fmt.Errorf("%w: id or reference is missing", usecase.ErrMalformed)
	}
	event := usecase.WebhookEvent{
		ID: w.ID, Type: w.Type, PaymentID: reference.String(), Payload: body, Result: domain.Result{ProviderRef: w.ChargeID},
	}
	switch w.Type {
	case "charge.paid":
		if w.Amount < 1 || w.Currency == "" {
			return usecase.WebhookEvent{}, fmt.Errorf("%w: amount is missing", usecase.ErrMalformed)
		}
		event.Result.Outcome, event.Result.Received = domain.OutcomePaid, domain.Money{Amount: w.Amount, Currency: w.Currency}
	case "charge.failed":
		event.Result.Outcome = domain.OutcomeFailed
	}
	return event, nil
}

func sign(secret config.Secret, timestamp string, body []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret.Reveal()))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return mac.Sum(nil)
}
