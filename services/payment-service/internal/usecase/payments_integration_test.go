//go:build integration

package usecase_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/testkit"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/infrastructure/provider/fake"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/usecase"
	fakepay "github.com/homepage408/golang-microservices/tools/fakepay/server"
)

const (
	apiKey        = config.Secret("integration-test-api-key-0123456789")
	webhookSecret = config.Secret("integration-test-webhook-0123456789")
	price         = 250_000
)

// bookings is a booking-service where everything costs the same.
type bookings struct {
	left time.Duration
	err  error
}

func (b *bookings) Payable(context.Context, string) (usecase.Payable, error) {
	return usecase.Payable{Amount: price, Currency: "IDR", ExpiresAt: time.Now().Add(b.left).UTC().Truncate(time.Microsecond)}, b.err
}

type suite struct {
	*usecase.Payments
	db       *pgxpool.Pool
	repo     *repository.Payments
	bookings *bookings
	pay      *httptest.Server
	// fault changes what the provider answers. It gets the real handler.
	fault *atomic.Pointer[func(w http.ResponseWriter, r *http.Request, next http.Handler)]
}

func newID() string { return uuid.Must(uuid.NewV7()).String() }

func requireCode(t *testing.T, what string, err error, want apperror.Code) {
	t.Helper()
	if err == nil || apperror.From(err).Code != want {
		t.Errorf("%s: %v, want %s", what, err, want)
	}
}

func together(n int, run func(i int)) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() { <-start; run(i) })
	}
	close(start)
	wg.Wait()
}

func (s suite) create(t *testing.T, booking string) domain.Payment {
	t.Helper()
	p, err := s.Create(t.Context(), newID(), booking)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func event(id, kind, payment string, amount int64, currency string) []byte {
	return fmt.Appendf(nil, `{"id":%q,"type":%q,"charge_id":"","reference":%q,"amount":%d,"currency":%q}`, id, kind, payment, amount, currency)
}

func (s suite) webhook(t *testing.T, body []byte) error {
	t.Helper()
	now := strconv.FormatInt(time.Now().Unix(), 10)
	return s.Webhook(t.Context(), "fake", now, fakepay.Sign(webhookSecret, now, body), body)
}

func (s suite) deliver(t *testing.T, body []byte) {
	t.Helper()
	if err := s.webhook(t, body); err != nil {
		t.Fatal(err)
	}
}

func (s suite) paid(t *testing.T, p domain.Payment) {
	t.Helper()
	s.deliver(t, event(newID(), "charge.paid", p.ID, p.Amount, p.Currency))
}

// checkout uses the page of the provider, which then sends no webhook.
func (s suite) checkout(t *testing.T, p domain.Payment, result string, amount int64) {
	t.Helper()
	form := url.Values{"result": {result}, "delivery": {"never"}, "amount": {strconv.FormatInt(amount, 10)}}
	resp, err := http.PostForm(p.CheckoutURL, form) //nolint:gosec,noctx // the local fakepay
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("checkout: %d", resp.StatusCode)
	}
}

func (s suite) charge(t *testing.T, payment string) (c fakepay.Charge) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.pay.URL+"/v1/charges/"+payment, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey.Reveal())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (s suite) get(t *testing.T, id string) domain.Payment {
	t.Helper()
	p, err := s.repo.ByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (s suite) requireStatus(t *testing.T, id string, want domain.Status) {
	t.Helper()
	if got := s.get(t, id).Status; got != want {
		t.Errorf("status = %s, want %s", got, want)
	}
}

func (s suite) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (s suite) count(t *testing.T, sql string, args ...any) (n int) {
	t.Helper()
	if err := s.db.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (s suite) messages(t *testing.T, topic, booking string) int {
	t.Helper()
	return s.count(t, `SELECT count(*) FROM outbox_events WHERE topic = $1 AND message_key = $2`, topic, booking)
}

func (s suite) refundNow(t *testing.T, id string) {
	t.Helper()
	s.exec(t, `UPDATE payments SET next_refund_at = now() WHERE id = $1 AND next_refund_at IS NOT NULL`, id)
	if err := s.RefundDue(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (s suite) setFault(f func(w http.ResponseWriter, r *http.Request, next http.Handler)) {
	s.fault.Store(&f)
}

// lostAnswer does the work, but the caller never hears about it.
func lostAnswer(w http.ResponseWriter, r *http.Request, next http.Handler) {
	next.ServeHTTP(httptest.NewRecorder(), r)
	w.WriteHeader(http.StatusBadGateway)
}

func broken(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
	w.WriteHeader(http.StatusServiceUnavailable)
}

// TestPayments runs its scenarios one after the other, and checks the audit
// trail after each of them.
func TestPayments(t *testing.T) {
	t.Parallel()
	pg := testkit.StartPostgres(t)
	pg.Migrate(t, "payment")
	db := pg.Open(t, "payment")
	// Connecting is slow on a busy machine, so it happens one by one before.
	var conns []*pgxpool.Conn
	for range db.Config().MaxConns {
		conn, err := db.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		conn.Release()
	}

	fault := &atomic.Pointer[func(http.ResponseWriter, *http.Request, http.Handler)]{}
	var provider http.Handler
	pay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f := fault.Load(); f != nil {
			(*f)(w, r, provider)
			return
		}
		provider.ServeHTTP(w, r)
	}))
	t.Cleanup(pay.Close)
	log := slog.New(slog.DiscardHandler)
	provider = fakepay.New(fakepay.Options{PublicURL: pay.URL, APIKey: apiKey, WebhookSecret: webhookSecret, Log: log})

	repo, shop := repository.NewPayments(db), &bookings{left: 10 * time.Minute}
	adapter := fake.New(fake.Options{
		BaseURL: pay.URL, APIKey: apiKey, WebhookSecret: webhookSecret, AllowHTTP: true,
		CheckoutHosts: []string{strings.TrimPrefix(pay.URL, "http://")},
	})
	s := suite{usecase.New(repo, adapter, shop, log), db, repo, shop, pay, fault}
	run := func(name string, scenario func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			scenario(t)
			fault.Store(nil)
			// Every payment has a gapless history that ends in its status.
			if n := s.count(t, `
				SELECT count(*) FROM payments p WHERE p.status IS DISTINCT FROM (
				    SELECT to_status FROM payment_transitions WHERE payment_id = p.id ORDER BY id DESC LIMIT 1)`); n != 0 {
				t.Errorf("%d payments changed without a record", n)
			}
			if n := s.count(t, `
				SELECT count(*) FROM (
				    SELECT from_status, lag(to_status) OVER (PARTITION BY payment_id ORDER BY id) AS previous FROM payment_transitions) h
				 WHERE from_status IS DISTINCT FROM previous`); n != 0 {
				t.Errorf("%d gaps in the history", n)
			}
		})
	}

	run("create", func(t *testing.T) {
		booking, user := newID(), newID()
		ids, errs := make([]string, 10), make([]error, 10)
		together(len(ids), func(i int) {
			p, err := s.Create(t.Context(), user, booking)
			ids[i], errs[i] = p.ID+p.CheckoutURL, err
		})
		if err := errors.Join(errs...); err != nil || len(slices.Compact(ids)) != 1 {
			t.Fatalf("payments = %v, %v", ids, err)
		}
		p := s.create(t, booking)
		if p.Status != domain.Pending || p.Amount != price || p.CheckoutURL == "" || p.UserID != user {
			t.Errorf("payment = %+v", p)
		}
		if n := s.count(t, `SELECT count(*) FROM payments WHERE booking_id = $1`, booking); n != 1 {
			t.Errorf("%d payments", n)
		}
		s.paid(t, p)
		_, err := s.Create(t.Context(), user, booking)
		requireCode(t, "already paid", err, apperror.BookingNotPayable)

		shop.left = 50 * time.Second
		_, err = s.Create(t.Context(), user, newID())
		requireCode(t, "too little time", err, apperror.BookingNotPayable)
		shop.left, shop.err = 10*time.Minute, apperror.New(apperror.NotFound)
		_, err = s.Create(t.Context(), user, newID())
		requireCode(t, "booking of somebody else", err, apperror.NotFound)
		shop.err = nil
	})

	run("the answer of the provider gets lost", func(t *testing.T) {
		booking := newID()
		s.setFault(lostAnswer)
		_, err := s.Create(t.Context(), newID(), booking)
		requireCode(t, "no answer", err, apperror.ServiceUnavailable)
		fault.Store(nil)
		first := s.charge(t, s.createdFor(t, booking))
		p := s.create(t, booking)
		if p.ID != first.Reference || p.ProviderRef != first.ID || p.CheckoutURL != first.CheckoutURL {
			t.Errorf("payment = %+v, first charge %+v", p, first)
		}

		// The user can also be faster than the second request.
		booking = newID()
		s.setFault(lostAnswer)
		_, err = s.Create(t.Context(), newID(), booking)
		requireCode(t, "no answer", err, apperror.ServiceUnavailable)
		fault.Store(nil)
		id := s.createdFor(t, booking)
		s.deliver(t, event(newID(), "charge.paid", id, price, "IDR"))
		s.requireStatus(t, id, domain.Succeeded)
	})

	run("forged webhooks", func(t *testing.T) {
		p := s.create(t, newID())
		body := event(newID(), "charge.paid", p.ID, p.Amount, p.Currency)
		at := func(d time.Duration) string { return strconv.FormatInt(time.Now().Add(d).Unix(), 10) }
		changed := []byte(strings.Replace(string(body), "250000", "250001", 1))
		now := at(0)
		for name, w := range map[string]struct {
			timestamp, signature string
			body                 []byte
		}{
			"no signature":       {now, "", body},
			"other secret":       {now, fakepay.Sign("another-secret", now, body), body},
			"changed body":       {now, fakepay.Sign(webhookSecret, now, body), changed},
			"changed timestamp":  {at(time.Second), fakepay.Sign(webhookSecret, now, body), body},
			"old":                {at(-6 * time.Minute), fakepay.Sign(webhookSecret, at(-6*time.Minute), body), body},
			"from the future":    {at(6 * time.Minute), fakepay.Sign(webhookSecret, at(6*time.Minute), body), body},
			"timestamp not a no": {"x", fakepay.Sign(webhookSecret, "x", body), body},
		} {
			requireCode(t, name, s.Webhook(t.Context(), "fake", w.timestamp, w.signature, w.body), apperror.InvalidSignature)
		}
		requireCode(t, "other provider", s.Webhook(t.Context(), "other", now, fakepay.Sign(webhookSecret, now, body), body), apperror.NotFound)
		requireCode(t, "unknown payment", s.webhook(t, event(newID(), "charge.paid", newID(), price, "IDR")), apperror.NotFound)
		requireCode(t, "no JSON", s.webhook(t, []byte("x")), apperror.ValidationFailed)
		requireCode(t, "no amount", s.webhook(t, event(newID(), "charge.paid", p.ID, 0, "IDR")), apperror.ValidationFailed)
		s.deliver(t, event(newID(), "charge.dancing", p.ID, price, "IDR"))
		s.requireStatus(t, p.ID, domain.Pending)
		if n := s.count(t, `SELECT count(*) FROM payment_webhook_events WHERE payment_id = $1`, p.ID); n != 0 {
			t.Errorf("%d events stored", n)
		}
	})

	run("repeated webhooks", func(t *testing.T) {
		for _, sameID := range []bool{true, false} {
			for range 10 {
				p := s.create(t, newID())
				id, errs := newID(), make([]error, 10)
				together(len(errs), func(i int) {
					eventID := id
					if !sameID {
						eventID = fmt.Sprint(id, i)
					}
					errs[i] = s.webhook(t, event(eventID, "charge.paid", p.ID, p.Amount, p.Currency))
				})
				if err := errors.Join(errs...); err != nil {
					t.Fatal(err)
				}
				s.requireStatus(t, p.ID, domain.Succeeded)
				if n := s.messages(t, "payment.succeeded", p.BookingID); n != 1 {
					t.Errorf("%d messages, want 1", n)
				}
			}
		}
		p := s.create(t, newID())
		id := newID()
		s.deliver(t, event(id, "charge.failed", p.ID, p.Amount, p.Currency))
		s.deliver(t, event(id, "charge.paid", p.ID, p.Amount, p.Currency)) // same ID, other content
		s.requireStatus(t, p.ID, domain.Failed)
		if n := s.count(t, `SELECT count(*) FROM payment_transitions WHERE payment_id = $1 AND provider_event_id = $2`, p.ID, id); n != 1 {
			t.Errorf("%d transitions name the event", n)
		}
	})

	run("webhooks in the wrong order", func(t *testing.T) {
		p := s.create(t, newID())
		s.paid(t, p)
		s.deliver(t, event(newID(), "charge.failed", p.ID, p.Amount, p.Currency))
		s.requireStatus(t, p.ID, domain.Succeeded)

		late := s.create(t, newID())
		s.deliver(t, event(newID(), "charge.failed", late.ID, late.Amount, late.Currency))
		s.requireStatus(t, late.ID, domain.Failed)
		s.paid(t, late)
		s.requireStatus(t, late.ID, domain.Succeeded)
		if n := s.messages(t, "payment.succeeded", late.BookingID); n != 1 {
			t.Errorf("%d messages, want 1", n)
		}
	})

	run("another amount", func(t *testing.T) {
		for _, got := range []domain.Money{{Amount: price - 1, Currency: "IDR"}, {Amount: price + 1, Currency: "IDR"}, {Amount: price, Currency: "USD"}} {
			p := s.create(t, newID())
			s.deliver(t, event(newID(), "charge.paid", p.ID, got.Amount, got.Currency))
			stored := s.get(t, p.ID)
			if stored.Status != domain.ReviewRequired || stored.Received != got || s.messages(t, "payment.succeeded", p.BookingID) != 0 {
				t.Errorf("payment = %+v", stored)
			}
			_, err := s.Create(t.Context(), newID(), p.BookingID)
			requireCode(t, "pay again during the review", err, apperror.BookingNotPayable)
		}

		p := s.create(t, newID())
		s.checkout(t, p, "paid", 1000)
		s.deliver(t, event(newID(), "charge.paid", p.ID, 1000, "IDR"))
		by := usecase.Operator{Name: "ani", Reason: "jumlah salah"}
		if err := s.CheckProblems(t.Context()); err == nil {
			t.Error("the reviews were not reported")
		}
		if err := repo.RetryRefund(t.Context(), p.ID, by); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("retry of a refund that never started: %v", err)
		}
		if err := repo.RefundReviewed(t.Context(), p.ID, by); err != nil {
			t.Fatal(err)
		}
		if err := repo.RefundReviewed(t.Context(), p.ID, by); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("second decision: %v", err)
		}
		s.refundNow(t, p.ID)
		s.requireStatus(t, p.ID, domain.Refunded)
		if r := s.charge(t, p.ID).Refunds; len(r) != 1 || r[0].Amount != 1000 {
			t.Errorf("refunds = %+v", r)
		}
		if n := s.count(t, `SELECT count(*) FROM outbox_events WHERE topic = 'payment.refunded' AND message_key = $1 AND payload->>'amount' = '1000'`, p.BookingID); n != 1 {
			t.Errorf("%d messages", n)
		}
		if n := s.count(t, `SELECT count(*) FROM payment_transitions WHERE payment_id = $1 AND actor_type = 'admin' AND actor_id = 'ani' AND reason = 'jumlah salah'`, p.ID); n != 1 {
			t.Error("the operator was not recorded")
		}
		s.exec(t, `UPDATE payments SET status = 'refunded', refund_reason = 'amount_mismatch', refunded_at = now() WHERE status = 'review_required'`)
		s.exec(t, `INSERT INTO payment_transitions (payment_id, from_status, to_status, actor_type)
			SELECT p.id, 'review_required', 'refunded', 'admin' FROM payments p
			 WHERE p.status = 'refunded' AND NOT EXISTS (SELECT FROM payment_transitions t WHERE t.payment_id = p.id AND t.to_status = 'refunded')`)
	})

	run("paid twice", func(t *testing.T) {
		booking := newID()
		first := s.create(t, booking)
		s.checkout(t, first, "paid", price)
		// The first one failed for us, so the user started again.
		s.deliver(t, event(newID(), "charge.failed", first.ID, price, "IDR"))
		second := s.create(t, booking)
		if second.ID == first.ID {
			t.Fatal("no new payment")
		}
		s.paid(t, first)
		s.requireStatus(t, first.ID, domain.RefundPending)
		s.paid(t, second)
		s.requireStatus(t, second.ID, domain.Succeeded)
		s.refundNow(t, first.ID)
		if p := s.get(t, first.ID); p.Status != domain.Refunded || p.RefundReason != domain.DuplicatePayment {
			t.Errorf("first payment = %+v", p)
		}
		if n := s.messages(t, "payment.succeeded", booking); n != 1 {
			t.Errorf("%d messages, want 1", n)
		}
	})

	run("late money while the user starts again", func(t *testing.T) {
		seen := map[domain.Status]int{}
		for range 40 {
			booking := newID()
			first := s.create(t, booking)
			s.deliver(t, event(newID(), "charge.failed", first.ID, price, "IDR"))
			var createErr, payErr error
			together(2, func(i int) {
				if i == 0 {
					_, createErr = s.Create(t.Context(), newID(), booking)
				} else {
					payErr = s.webhook(t, event(newID(), "charge.paid", first.ID, price, "IDR"))
				}
			})
			if payErr != nil {
				t.Fatal(payErr)
			}
			got := s.get(t, first.ID).Status
			seen[got]++
			if createErr != nil {
				requireCode(t, "create", createErr, apperror.BookingNotPayable)
			}
			if want := map[bool]domain.Status{true: domain.RefundPending, false: domain.Succeeded}[createErr == nil]; got != want {
				t.Fatalf("status = %s, want %s", got, want)
			}
		}
		t.Logf("results: %v", seen)
		// These charges were never paid at the provider.
		s.exec(t, `UPDATE payments SET next_refund_at = now() + interval '1 day' WHERE status = 'refund_pending'`)
	})

	run("a rejected payment is refunded once", func(t *testing.T) {
		p := s.create(t, newID())
		if err := s.Rejected(t.Context(), p.ID, p.BookingID); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("rejected before it was paid: %v", err)
		}
		s.checkout(t, p, "paid", price)
		s.paid(t, p)
		if err := s.Rejected(t.Context(), p.ID, newID()); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("rejected by another booking: %v", err)
		}
		errs := make([]error, 5)
		together(len(errs), func(i int) { errs[i] = s.Rejected(t.Context(), p.ID, p.BookingID) })
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		together(len(errs), func(i int) { errs[i] = s.RefundDue(t.Context()) })
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		if got := s.get(t, p.ID); got.Status != domain.Refunded || got.RefundReason != domain.BookingNotPayable {
			t.Errorf("payment = %+v", got)
		}
		if err := s.Rejected(t.Context(), p.ID, p.BookingID); err != nil {
			t.Errorf("repeated after the refund: %v", err)
		}
		if err := s.Confirmed(t.Context(), p.ID, p.BookingID); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("confirmed after the refund: %v", err)
		}
		if n := len(s.charge(t, p.ID).Refunds); n != 1 || s.messages(t, "payment.refunded", p.BookingID) != 1 {
			t.Errorf("%d refunds, %d messages", n, s.messages(t, "payment.refunded", p.BookingID))
		}
	})

	run("refunds that fail", func(t *testing.T) {
		start := func() domain.Payment {
			p := s.create(t, newID())
			s.checkout(t, p, "paid", price)
			s.paid(t, p)
			if err := s.Rejected(t.Context(), p.ID, p.BookingID); err != nil {
				t.Fatal(err)
			}
			return p
		}
		p := start()
		s.setFault(lostAnswer)
		s.refundNow(t, p.ID)
		s.requireStatus(t, p.ID, domain.RefundPending)
		if n := s.count(t, `SELECT count(*) FROM payments WHERE id = $1 AND next_refund_at > now() + interval '10 seconds'`, p.ID); n != 1 {
			t.Error("the next attempt has no pause")
		}
		fault.Store(nil)
		s.refundNow(t, p.ID)
		s.requireStatus(t, p.ID, domain.Refunded)
		if n := len(s.charge(t, p.ID).Refunds); n != 1 {
			t.Errorf("%d refunds, want 1", n)
		}

		p = start()
		s.setFault(broken)
		for i := range 10 {
			if s.get(t, p.ID).RefundStopped {
				t.Fatalf("stopped after %d attempts", i)
			}
			s.refundNow(t, p.ID)
		}
		fault.Store(nil)
		s.refundNow(t, p.ID)
		if got := s.get(t, p.ID); !got.RefundStopped || got.RefundAttempts != 10 {
			t.Fatalf("payment = %+v", got)
		}
		if err := s.CheckProblems(t.Context()); err == nil {
			t.Error("the stopped refund was not reported")
		}
		if err := repo.RetryRefund(t.Context(), p.ID, usecase.Operator{Name: "ani", Reason: "provider pulih"}); err != nil {
			t.Fatal(err)
		}
		s.refundNow(t, p.ID)
		s.requireStatus(t, p.ID, domain.Refunded)
		if err := s.CheckProblems(t.Context()); err != nil {
			t.Error(err)
		}
	})

	run("reconciliation", func(t *testing.T) {
		s.exec(t, `UPDATE payments SET created_at = now() WHERE status = 'pending'`) // of other scenarios
		age := func(p domain.Payment) {
			s.exec(t, `UPDATE payments SET created_at = now() - interval '1 minute' WHERE id = $1`, p.ID)
		}
		due := func(p domain.Payment) {
			s.exec(t, `UPDATE payments SET expires_at = now() - interval '1 second' WHERE id = $1`, p.ID)
		}

		lost, failed, open, unknown := s.create(t, newID()), s.create(t, newID()), s.create(t, newID()), s.create(t, newID())
		s.checkout(t, lost, "paid", price)
		s.checkout(t, failed, "failed", price)
		due(open) // the booking ended, but the provider still takes money
		// A payment whose charge never reached the provider.
		s.setFault(broken)
		_, err := s.Create(t.Context(), newID(), unknown.ID)
		requireCode(t, "provider down", err, apperror.ServiceUnavailable)
		missing := s.get(t, s.createdFor(t, unknown.ID))
		fresh := s.create(t, unknown.BookingID)
		for _, p := range []domain.Payment{lost, failed, open, missing} {
			age(p)
		}
		if err := s.Reconcile(t.Context()); err == nil {
			t.Error("the outage was not reported")
		}
		s.requireStatus(t, lost.ID, domain.Pending)

		// One that cannot be checked, before the others.
		s.setFault(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			if strings.HasSuffix(r.URL.Path, failed.ID) {
				broken(w, r, next)
				return
			}
			next.ServeHTTP(w, r)
		})
		if err := s.Reconcile(t.Context()); err == nil || !strings.Contains(err.Error(), failed.ID) || strings.Contains(err.Error(), lost.ID) {
			t.Errorf("Reconcile() = %v", err)
		}
		s.requireStatus(t, lost.ID, domain.Succeeded)
		s.requireStatus(t, failed.ID, domain.Pending)
		s.requireStatus(t, missing.ID, domain.Pending)
		if s.messages(t, "payment.succeeded", lost.BookingID) != 1 {
			t.Error("the booking was not told")
		}

		fault.Store(nil)
		due(missing)
		if err := s.Reconcile(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.requireStatus(t, failed.ID, domain.Failed)
		s.requireStatus(t, missing.ID, domain.Expired)
		s.requireStatus(t, open.ID, domain.Pending)
		s.requireStatus(t, fresh.ID, domain.Pending)

		s.checkout(t, open, "paid", price)
		if err := s.Reconcile(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.requireStatus(t, open.ID, domain.Succeeded)
		s.paid(t, open) // the webhook arrives after all
		if n := s.messages(t, "payment.succeeded", open.BookingID); n != 1 {
			t.Errorf("%d messages, want 1", n)
		}

		// A wrong address must not end payments.
		s.setFault(func(w http.ResponseWriter, _ *http.Request, _ http.Handler) { w.WriteHeader(http.StatusNotFound) })
		age(fresh)
		due(fresh)
		if err := s.Reconcile(t.Context()); err == nil {
			t.Error("an answer of another server was accepted")
		}
		s.requireStatus(t, fresh.ID, domain.Pending)
	})

	run("paid without tickets", func(t *testing.T) {
		s.exec(t, `UPDATE payments SET booking_confirmed_at = now() WHERE status = 'succeeded'`) // of other scenarios
		p := s.create(t, newID())
		s.paid(t, p)
		if err := s.CheckProblems(t.Context()); err != nil {
			t.Errorf("reported too early: %v", err)
		}
		s.exec(t, `UPDATE payments SET paid_at = now() - interval '16 minutes' WHERE id = $1`, p.ID)
		if err := s.CheckProblems(t.Context()); err == nil {
			t.Error("not reported")
		}
		for range 2 {
			if err := s.Confirmed(t.Context(), p.ID, p.BookingID); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.CheckProblems(t.Context()); err != nil {
			t.Error(err)
		}
		if err := s.Rejected(t.Context(), p.ID, p.BookingID); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("rejected after the tickets were issued: %v", err)
		}
	})

	run("the audit trail cannot be changed", func(t *testing.T) {
		for _, sql := range []string{
			`UPDATE payment_transitions SET reason = 'x'`, `DELETE FROM payment_transitions`,
			`UPDATE payment_webhook_events SET payload = '{}'`, `DELETE FROM payment_webhook_events`,
		} {
			_, err := db.Exec(t.Context(), sql)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Errorf("%s: %v", sql, err)
			}
		}
	})
}

// createdFor returns the ID of the only payment of a booking.
func (s suite) createdFor(t *testing.T, booking string) (id string) {
	t.Helper()
	if err := s.db.QueryRow(t.Context(), `SELECT id FROM payments WHERE booking_id = $1`, booking).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
