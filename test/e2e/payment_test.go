//go:build integration

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/testkit"
)

// checkout presses the button on the page of the payment provider.
func checkout(t *testing.T, page string, form url.Values) {
	t.Helper()
	resp, err := http.PostForm(page, form) //nolint:gosec,noctx // the local fakepay
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("checkout: %d", resp.StatusCode)
	}
}

// refunds returns the amounts that the provider sent back for a payment.
func (p *platform) refunds(t *testing.T, paymentID string) (amounts []int64) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, p.payURL+"/v1/charges/"+paymentID, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+payKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var charge struct{ Refunds []struct{ Amount int64 } }
	if err := json.NewDecoder(resp.Body).Decode(&charge); err != nil {
		t.Fatal(err)
	}
	for _, r := range charge.Refunds {
		amounts = append(amounts, r.Amount)
	}
	return amounts
}

// testPayment covers milestone 7. Every order costs 1000000.
func testPayment(t *testing.T, p *platform, kafka *testkit.Kafka, buyer, other *browser, order string) {
	t.Helper()
	payments, bookings := p.pg.Open(t, "payment"), p.pg.Open(t, "booking")
	book := func(key string) (path string) {
		t.Helper()
		buyer.key = key
		return "/bookings/" + buyer.expect(t, "POST", "/bookings", order, 201, "").Data["booking_id"].(string)
	}
	pay := func(path string) (id, page string) {
		t.Helper()
		r := buyer.expect(t, "POST", path+"/payments", "", 201, "").Data
		id, page = r["payment_id"].(string), r["checkout_url"].(string)
		if r["status"] != "pending" || !strings.HasPrefix(page, p.payURL+"/pay/") {
			t.Fatalf("payment = %v", r)
		}
		return id, page
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(40 * time.Second); !ok(); time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				t.Fatalf("timeout: %s\n%s", what, p.logs)
			}
		}
	}
	paymentIs := func(id, want string) func() bool {
		return func() bool {
			var status string
			if err := payments.QueryRow(t.Context(), `SELECT status FROM payments WHERE id = $1`, id).Scan(&status); err != nil {
				t.Fatal(err)
			}
			return status == want
		}
	}
	bookingIs := func(path, want string) func() bool {
		return func() bool { return buyer.expect(t, "GET", path, "", 200, "").Data["status"] == want }
	}

	path := book("pesanan-dibayar-1")
	other.expect(t, "POST", path+"/payments", "", 404, "NOT_FOUND")
	id, page := pay(path)
	if again, samePage := pay(path); again != id || samePage != page {
		t.Errorf("a second payment %s was opened", again)
	}

	forged, err := http.NewRequestWithContext(t.Context(), http.MethodPost, p.url+"/api/v1/webhooks/payments/fake",
		strings.NewReader(`{"id":"evt_x","type":"charge.paid","reference":"`+id+`","amount":1000000,"currency":"IDR"}`))
	if err != nil {
		t.Fatal(err)
	}
	forged.Header.Set("X-Webhook-Timestamp", "1800000000")
	forged.Header.Set("X-Webhook-Signature", strings.Repeat("ab", 32))
	resp, err := http.DefaultClient.Do(forged)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !paymentIs(id, "pending")() {
		t.Fatalf("forged webhook: %d", resp.StatusCode)
	}

	checkout(t, page, url.Values{"result": {"paid"}, "delivery": {"twice"}})
	wait("booking confirmed", bookingIs(path, "confirmed"))
	tickets, _ := buyer.expect(t, "GET", path, "", 200, "").Data["tickets"].([]any)
	if len(tickets) != 4 {
		t.Fatalf("tickets = %v", tickets)
	}
	for _, ticket := range tickets {
		if code, _ := ticket.(map[string]any)["code"].(string); code == "" || strings.Contains(p.logs.String(), code) {
			t.Error("a ticket code is missing, or was logged")
		}
	}
	other.expect(t, "GET", path, "", 404, "NOT_FOUND")
	buyer.expect(t, "POST", path+"/payments", "", 409, "BOOKING_NOT_PAYABLE")
	buyer.expect(t, "POST", path+"/cancel", "", 409, "BOOKING_NOT_CANCELLABLE")

	// The booking ends while the user is on the page of the provider.
	path = book("pesanan-terlambat")
	id, page = pay(path)
	if _, err := bookings.Exec(t.Context(), `UPDATE bookings SET expires_at = now() WHERE id = $1`, strings.TrimPrefix(path, "/bookings/")); err != nil {
		t.Fatal(err)
	}
	wait("booking expired", bookingIs(path, "expired"))
	checkout(t, page, url.Values{"result": {"paid"}})
	wait("late payment refunded", paymentIs(id, "refunded"))
	if got := p.refunds(t, id); len(got) != 1 || got[0] != 1_000_000 {
		t.Errorf("refunds = %v", got)
	}
	if !bookingIs(path, "expired")() {
		t.Error("the late payment changed the booking")
	}
	if m := next(t, kafka, events.PaymentRefunded); string(m.Key) != strings.TrimPrefix(path, "/bookings/") {
		t.Errorf("message = %s: %s", m.Key, m.Value)
	}

	// The user pays too little, and an operator sends the money back.
	path = book("pesanan-kurang-bayar")
	id, page = pay(path)
	checkout(t, page, url.Values{"result": {"paid"}, "amount": {"1000"}})
	wait("payment in review", paymentIs(id, "review_required"))
	admin := func(command, answer string) (string, error) {
		cmd := exec.CommandContext(t.Context(), filepath.Join(p.bin, "payment-admin"), command, id, "ani", "jumlah salah") //nolint:gosec // built by start
		cmd.Env, cmd.Stdin = p.paymentEnv, strings.NewReader(answer)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := admin("retry-refund", "yes\n"); err == nil {
		t.Errorf("retry-refund worked in review: %s", out)
	}
	if out, err := admin("refund-review", "no\n"); err == nil || !strings.Contains(out, "Received: 1000 IDR") || !paymentIs(id, "review_required")() {
		t.Errorf("refund-review without confirmation: %v\n%s", err, out)
	}
	if out, err := admin("refund-review", "yes\n"); err != nil {
		t.Fatalf("refund-review: %v\n%s", err, out)
	}
	wait("reviewed payment refunded", paymentIs(id, "refunded"))
	if got := p.refunds(t, id); len(got) != 1 || got[0] != 1000 {
		t.Errorf("refunds = %v", got)
	}
	buyer.expect(t, "POST", path+"/payments", "", 201, "") // the booking can still be paid

	// Nobody paid without getting tickets or the money back.
	wait("all payments settled", func() bool {
		var open int
		if err := payments.QueryRow(t.Context(), `
			SELECT count(*) FROM payments WHERE status IN ('review_required', 'refund_pending')
			    OR (status = 'succeeded' AND booking_confirmed_at IS NULL)`).Scan(&open); err != nil {
			t.Fatal(err)
		}
		return open == 0
	})
	var stock int
	if err := bookings.QueryRow(t.Context(), `SELECT sold FROM ticket_inventory`).Scan(&stock); err != nil || stock != 4 {
		t.Errorf("sold = %d, %v", stock, err)
	}
	for _, secret := range []string{payKey, paySecret} {
		if strings.Contains(p.logs.String(), secret) {
			t.Error("a secret was logged")
		}
	}
}
