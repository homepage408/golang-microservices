// Package server simulates a payment provider without real money. It keeps
// everything in memory.
package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/homepage408/golang-microservices/pkg/backoff"
	"github.com/homepage408/golang-microservices/pkg/config"
)

const (
	webhookAttempts = 6
	maxBody         = 1 << 16
)

// Options configures a Server.
type Options struct {
	// PublicURL is where users reach the payment page.
	PublicURL     string
	WebhookURL    string
	APIKey        config.Secret
	WebhookSecret config.Secret
	// LateBy is the pause before a webhook that the user chose to delay.
	LateBy time.Duration
	Log    *slog.Logger
}

// Refund is money that went back.
type Refund struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
	key      string
}

// Charge is a bill.
type Charge struct {
	ID               string    `json:"id"`
	Reference        string    `json:"reference"`
	Status           string    `json:"status"`
	Amount           int64     `json:"amount"`
	Currency         string    `json:"currency"`
	ReceivedAmount   int64     `json:"received_amount"`
	ReceivedCurrency string    `json:"received_currency"`
	ExpiresAt        time.Time `json:"expires_at"`
	CheckoutURL      string    `json:"checkout_url"`
	Refunds          []Refund  `json:"refunds"`
}

// Server is an http.Handler.
type Server struct {
	opts Options
	mux  *http.ServeMux
	http *http.Client

	mu          sync.Mutex
	byID        map[string]*Charge
	byReference map[string]*Charge
}

// New returns a server without any charges.
func New(opts Options) *Server {
	s := &Server{
		opts: opts, mux: http.NewServeMux(), http: &http.Client{Timeout: 10 * time.Second},
		byID: map[string]*Charge{}, byReference: map[string]*Charge{},
	}
	s.mux.HandleFunc("POST /v1/charges", s.authorized(s.createCharge))
	s.mux.HandleFunc("GET /v1/charges/{reference}", s.authorized(s.getCharge))
	s.mux.HandleFunc("POST /v1/refunds", s.authorized(s.refund))
	s.mux.HandleFunc("GET /pay/{id}", s.page)
	s.mux.HandleFunc("POST /pay/{id}", s.pay)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	s.mux.ServeHTTP(w, r)
}

func (s *Server) authorized(next http.HandlerFunc) http.HandlerFunc {
	want := []byte("Bearer " + s.opts.APIKey.Reveal())
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			fail(w, http.StatusUnauthorized, "invalid_api_key")
			return
		}
		next(w, r)
	}
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, code string) {
	answer(w, status, map[string]string{"error": code})
}

func newID(prefix string) string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // never fails
	return prefix + hex.EncodeToString(raw)
}

// expire closes a charge that is too old. The caller holds the lock.
func (c *Charge) expire() {
	if c.Status == "pending" && time.Now().After(c.ExpiresAt) {
		c.Status = "expired"
	}
}

func (s *Server) createCharge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reference string    `json:"reference"`
		Amount    int64     `json:"amount"`
		Currency  string    `json:"currency"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	err := json.NewDecoder(r.Body).Decode(&req)
	// Reference and idempotency key are the same thing here.
	if err != nil || req.Reference == "" || req.Amount < 1 || req.Currency == "" || r.Header.Get("Idempotency-Key") != req.Reference {
		fail(w, http.StatusBadRequest, "invalid_request")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.byReference[req.Reference]; c != nil {
		if c.Amount != req.Amount || c.Currency != req.Currency {
			fail(w, http.StatusConflict, "idempotency_key_reused")
			return
		}
		answer(w, http.StatusOK, c)
		return
	}
	id := newID("ch_")
	c := &Charge{
		ID: id, Reference: req.Reference, Status: "pending", Amount: req.Amount, Currency: req.Currency,
		ExpiresAt: req.ExpiresAt, CheckoutURL: s.opts.PublicURL + "/pay/" + id, Refunds: []Refund{},
	}
	s.byID[id], s.byReference[req.Reference] = c, c
	answer(w, http.StatusCreated, c)
}

func (s *Server) getCharge(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.byReference[r.PathValue("reference")]
	if c == nil {
		fail(w, http.StatusNotFound, "charge_not_found")
		return
	}
	c.expire()
	answer(w, http.StatusOK, c)
}

func (s *Server) refund(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reference string `json:"reference"`
		Amount    int64  `json:"amount"`
		Currency  string `json:"currency"`
	}
	key := r.Header.Get("Idempotency-Key")
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || key == "" || req.Amount < 1 {
		fail(w, http.StatusBadRequest, "invalid_request")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.byReference[req.Reference]
	if c == nil {
		fail(w, http.StatusNotFound, "charge_not_found")
		return
	}
	left := c.ReceivedAmount
	for _, done := range c.Refunds {
		if done.key == key {
			if done.Amount != req.Amount || done.Currency != req.Currency {
				fail(w, http.StatusConflict, "idempotency_key_reused")
				return
			}
			answer(w, http.StatusOK, done)
			return
		}
		left -= done.Amount
	}
	if c.Status != "paid" || req.Amount > left || req.Currency != c.ReceivedCurrency {
		fail(w, http.StatusConflict, "not_refundable")
		return
	}
	c.Refunds = append(c.Refunds, Refund{Amount: req.Amount, Currency: req.Currency, Status: "succeeded", key: key})
	s.opts.Log.Info("refunded", "reference", c.Reference, "amount", req.Amount)
	answer(w, http.StatusCreated, c.Refunds[len(c.Refunds)-1])
}

var checkout = template.Must(template.New("checkout").Parse(`<!DOCTYPE html>
<html lang="id">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>fakepay</title>
<style>
body { font-family: system-ui, sans-serif; max-width: 30rem; margin: 3rem auto; padding: 0 1rem; line-height: 1.5; }
label, button { display: block; margin: .75rem 0; }
input, select, button { font: inherit; padding: .5rem; }
</style>
</head>
<body>
<h1>fakepay</h1>
<p>Halaman simulasi. Tidak ada uang sungguhan.</p>
<p>Tagihan: <strong>{{.Amount}} {{.Currency}}</strong><br>Status: <strong>{{.Status}}</strong></p>
{{if eq .Status "pending"}}
<form method="post">
<label>Jumlah yang dibayar <input name="amount" type="number" min="1" value="{{.Amount}}"></label>
<label>Webhook
<select name="delivery">
<option value="once">Kirim sekali</option>
<option value="twice">Kirim dua kali</option>
<option value="late">Kirim terlambat</option>
<option value="never">Jangan kirim</option>
</select></label>
<button name="result" value="paid">Bayar</button>
<button name="result" value="failed">Gagalkan</button>
</form>
{{end}}
</body>
</html>
`))

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	c := s.byID[r.PathValue("id")]
	if c == nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	c.expire()
	shown := *c
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	_ = checkout.Execute(w, shown)
}

func (s *Server) pay(w http.ResponseWriter, r *http.Request) {
	result, delivery := r.PostFormValue("result"), r.PostFormValue("delivery")
	s.mu.Lock()
	c := s.byID[r.PathValue("id")]
	if c == nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	c.expire()
	if c.Status != "pending" || (result != "paid" && result != "failed") {
		s.mu.Unlock()
		http.Error(w, "tagihan ini tidak bisa dibayar lagi", http.StatusConflict)
		return
	}
	c.Status = result
	amount := c.Amount
	if result == "paid" {
		if given, err := strconv.ParseInt(r.PostFormValue("amount"), 10, 64); err == nil && given > 0 {
			amount = given
		}
		c.ReceivedAmount, c.ReceivedCurrency = amount, c.Currency
	}
	body, err := json.Marshal(map[string]any{
		"id": newID("evt_"), "type": "charge." + result, "charge_id": c.ID, "reference": c.Reference,
		"amount": amount, "currency": c.Currency, "created_at": time.Now().UTC(),
	})
	reference := c.Reference
	s.mu.Unlock()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	copies, wait := 1, time.Duration(0)
	switch delivery {
	case "twice":
		copies = 2
	case "late":
		wait = s.opts.LateBy
	case "never":
		copies = 0
	}
	for range copies {
		// Sent after the user has got the answer, like a real provider.
		go s.deliver(context.WithoutCancel(r.Context()), reference, body, wait)
	}
	http.Redirect(w, r, "/pay/"+r.PathValue("id"), http.StatusSeeOther)
}

// deliver repeats a webhook until it is accepted.
func (s *Server) deliver(ctx context.Context, reference string, body []byte, wait time.Duration) {
	log := s.opts.Log.With("reference", reference)
	backoff.Sleep(ctx, wait)
	for attempt := 1; attempt <= webhookAttempts; attempt++ {
		err := s.post(ctx, body)
		if err == nil {
			log.Info("webhook delivered", "attempt", attempt)
			return
		}
		log.Warn("webhook not accepted", "attempt", attempt, "error", err)
		backoff.Sleep(ctx, backoff.Delay(attempt, time.Second, 30*time.Second))
	}
	log.Error("webhook given up")
}

func (s *Server) post(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.opts.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Timestamp", timestamp)
	req.Header.Set("X-Webhook-Signature", Sign(s.opts.WebhookSecret, timestamp, body))
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
	if err = errors.Join(err, resp.Body.Close()); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

// Sign returns the signature of a webhook.
func Sign(secret config.Secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret.Reveal()))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
