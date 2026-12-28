//go:build integration

package usecase_test

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/testkit"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/usecase"
)

type suite struct {
	*usecase.Bookings
	db   *pgxpool.Pool
	repo *repository.Bookings
}

func newID() string { return uuid.Must(uuid.NewV7()).String() }

func requireCode(t *testing.T, what string, err error, want apperror.Code) {
	t.Helper()
	if err == nil || apperror.From(err).Code != want {
		t.Errorf("%s: %v, want %s", what, err, want)
	}
}

// onSale adds an event with one ticket type per total. The first type costs
// 100000, the second 200000 and so on.
func (s suite) onSale(t *testing.T, totals ...int32) (eventID string, types []string) {
	t.Helper()
	eventID = newID()
	stock := make([]domain.Stock, len(totals))
	for i, total := range totals {
		types = append(types, newID())
		stock[i] = domain.Stock{
			TicketTypeID: types[i], Name: fmt.Sprintf("Jenis %d", i), PriceAmount: int64(i+1) * 100_000, Currency: "IDR", Total: total,
			SalesStartAt: time.Now().Add(-time.Hour), SalesEndAt: time.Now().Add(time.Hour),
		}
	}
	for range 2 { // Kafka may deliver twice
		if err := s.repo.AddStock(t.Context(), eventID, "Konser", stock); err != nil {
			t.Fatal(err)
		}
	}
	return eventID, types
}

func (s suite) remaining(t *testing.T, eventID string) (result []int32) {
	t.Helper()
	items, err := s.Availability(t.Context(), eventID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		result = append(result, item.Remaining)
	}
	return result
}

func (s suite) requireRemaining(t *testing.T, eventID string, want ...int32) {
	t.Helper()
	if got := s.remaining(t, eventID); !slices.Equal(got, want) {
		t.Errorf("remaining = %v, want %v", got, want)
	}
}

func (s suite) book(t *testing.T, user, event string, wishes ...domain.Wish) domain.Booking {
	t.Helper()
	b, err := s.Create(t.Context(), user, event, newID(), wishes)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (s suite) makeDue(t *testing.T, ids ...string) {
	t.Helper()
	if _, err := s.db.Exec(t.Context(), `UPDATE bookings SET expires_at = now() - interval '1 second' WHERE id = ANY($1::uuid[])`, ids); err != nil {
		t.Fatal(err)
	}
}

// history returns the audit trail as "from>to by actor".
func (s suite) history(t *testing.T, id string) (result []string) {
	t.Helper()
	rows, err := s.db.Query(t.Context(), `
		SELECT COALESCE(from_status, '') || '>' || to_status || ' by ' || actor_type FROM booking_transitions WHERE booking_id = $1 ORDER BY id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		result = append(result, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func (s suite) expiredMessages(t *testing.T, id string) (n int) {
	t.Helper()
	if err := s.db.QueryRow(t.Context(), `SELECT count(*) FROM outbox_events WHERE topic = 'booking.expired' AND message_key = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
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

// TestBookings runs its scenarios one after the other, and checks the stock
// after each of them.
func TestBookings(t *testing.T) {
	t.Parallel()
	pg := testkit.StartPostgres(t)
	pg.Migrate(t, "booking")
	db := pg.Open(t, "booking")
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
	repo := repository.NewBookings(db)
	s := suite{usecase.New(repo, 10*time.Minute, slog.New(slog.DiscardHandler)), db, repo}
	run := func(name string, scenario func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			scenario(t)
			if err := s.CheckStock(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}

	run("a booking", func(t *testing.T) {
		event, types := s.onSale(t, 10, 10)
		user, other := newID(), newID()
		b := s.book(t, user, event, domain.Wish{TicketTypeID: types[1], Quantity: 1}, domain.Wish{TicketTypeID: types[0], Quantity: 3})
		if b.Status != domain.Pending || b.TotalAmount != 500_000 || b.Currency != "IDR" || b.EventTitle != "Konser" || len(b.Items) != 2 {
			t.Errorf("booking = %+v", b)
		}
		if hold := time.Until(b.ExpiresAt); hold < 9*time.Minute || hold > 10*time.Minute+time.Second {
			t.Errorf("held for %s", hold)
		}
		s.requireRemaining(t, event, 7, 9)

		got, err := s.Get(t.Context(), b.ID, user)
		if err != nil || got.TotalAmount != b.TotalAmount || !got.ExpiresAt.Equal(b.ExpiresAt) || !slices.Equal(got.Items, b.Items) || len(got.Tickets) != 0 {
			t.Errorf("stored = %+v, %v\nwant %+v", got, err, b)
		}
		if p, err := s.Payable(t.Context(), b.ID, user); err != nil || p.TotalAmount != 500_000 {
			t.Errorf("payable = %+v, %v", p, err)
		}
		_, err = s.Get(t.Context(), b.ID, other)
		requireCode(t, "get by another user", err, apperror.NotFound)
		_, err = s.Payable(t.Context(), b.ID, other)
		requireCode(t, "payable by another user", err, apperror.NotFound)
		_, err = s.Cancel(t.Context(), b.ID, other)
		requireCode(t, "cancel by another user", err, apperror.NotFound)
		_, err = s.Create(t.Context(), user, event, newID(), []domain.Wish{{TicketTypeID: types[0], Quantity: 1}})
		requireCode(t, "second unpaid booking", err, apperror.PendingBookingExists)
		s.requireRemaining(t, event, 7, 9)

		cancelled, err := s.Cancel(t.Context(), b.ID, user)
		if err != nil || cancelled.Status != domain.Cancelled {
			t.Fatalf("cancelled = %+v, %v", cancelled, err)
		}
		s.requireRemaining(t, event, 10, 10)
		_, err = s.Cancel(t.Context(), b.ID, user)
		requireCode(t, "cancel twice", err, apperror.BookingNotCancellable)
		_, err = s.Payable(t.Context(), b.ID, user)
		requireCode(t, "pay a cancelled booking", err, apperror.BookingNotPayable)
		if h := s.history(t, b.ID); !slices.Equal(h, []string{">pending_payment by user", "pending_payment>cancelled by user"}) {
			t.Errorf("history = %v", h)
		}
		s.book(t, user, event, domain.Wish{TicketTypeID: types[0], Quantity: 1})
	})

	run("what cannot be booked", func(t *testing.T) {
		event, types := s.onSale(t, 1, 5)
		otherEvent, _ := s.onSale(t, 5)
		create := func(event string, wishes ...domain.Wish) error {
			_, err := s.Create(t.Context(), newID(), event, newID(), wishes)
			return err
		}
		requireCode(t, "second type sold out", create(event, domain.Wish{TicketTypeID: types[1], Quantity: 1}, domain.Wish{TicketTypeID: types[0], Quantity: 2}), apperror.TicketsUnavailable)
		requireCode(t, "unknown type", create(event, domain.Wish{TicketTypeID: newID(), Quantity: 1}), apperror.TicketsUnavailable)
		requireCode(t, "one unknown type", create(event, domain.Wish{TicketTypeID: types[1], Quantity: 1}, domain.Wish{TicketTypeID: newID(), Quantity: 1}), apperror.TicketsUnavailable)
		requireCode(t, "type of another event", create(otherEvent, domain.Wish{TicketTypeID: types[0], Quantity: 1}), apperror.TicketsUnavailable)
		requireCode(t, "five tickets", create(event, domain.Wish{TicketTypeID: types[1], Quantity: 5}), apperror.ValidationFailed)
		for _, period := range []string{"sales_start_at = now() + interval '1 minute'", "sales_start_at = now() - interval '2 hours', sales_end_at = now()"} {
			if _, err := db.Exec(t.Context(), `UPDATE ticket_inventory SET `+period+` WHERE ticket_type_id = $1`, types[1]); err != nil {
				t.Fatal(err)
			}
			requireCode(t, period, create(event, domain.Wish{TicketTypeID: types[1], Quantity: 1}), apperror.TicketsUnavailable)
		}
		s.requireRemaining(t, event, 1, 5)
		_, err := s.Availability(t.Context(), newID())
		requireCode(t, "unknown event", err, apperror.NotFound)
	})

	run("200 buyers, 50 tickets", func(t *testing.T) {
		event, types := s.onSale(t, 50)
		errs := make([]error, 200)
		together(len(errs), func(i int) {
			_, errs[i] = s.Create(t.Context(), newID(), event, newID(), []domain.Wish{{TicketTypeID: types[0], Quantity: 1}})
		})
		booked := 0
		for _, err := range errs {
			if err == nil {
				booked++
			} else {
				requireCode(t, "a buyer who is too late", err, apperror.TicketsUnavailable)
			}
		}
		if booked != 50 {
			t.Errorf("%d bookings, want 50", booked)
		}
		s.requireRemaining(t, event, 0)
	})

	run("the last tickets of two types", func(t *testing.T) {
		// Many want one of each, but the second type is short. The first type
		// must not lose tickets to bookings that failed.
		event, types := s.onSale(t, 40, 7)
		var mu sync.Mutex
		booked := 0
		together(40, func(int) {
			_, err := s.Create(t.Context(), newID(), event, newID(), []domain.Wish{{TicketTypeID: types[0], Quantity: 1}, {TicketTypeID: types[1], Quantity: 1}})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				booked++
			} else {
				requireCode(t, "a buyer who is too late", err, apperror.TicketsUnavailable)
			}
		})
		if booked != 7 {
			t.Errorf("%d bookings, want 7", booked)
		}
		s.requireRemaining(t, event, 33, 0)
	})

	run("repeated requests", func(t *testing.T) {
		for range 25 {
			// One ticket, so that a repetition also finds the event sold out.
			event, types := s.onSale(t, 1, 5)
			user, key, wishes := newID(), newID(), []domain.Wish{{TicketTypeID: types[0], Quantity: 1}}
			ids, errs := make([]string, 20), make([]error, 20)
			together(len(ids), func(i int) {
				b, err := s.Create(t.Context(), user, event, key, wishes)
				ids[i], errs[i] = b.ID, err
			})
			for i := range ids {
				if errs[i] != nil || ids[i] != ids[0] {
					t.Fatalf("request %d: %q, %v; the first got %q", i, ids[i], errs[i], ids[0])
				}
			}
			s.requireRemaining(t, event, 0, 5)
			_, err := s.Create(t.Context(), user, event, key, []domain.Wish{{TicketTypeID: types[1], Quantity: 1}})
			requireCode(t, "same key, other tickets", err, apperror.IdempotencyKeyReused)
			// Keys of different users have nothing to do with each other.
			if b, err := s.Create(t.Context(), newID(), event, key, []domain.Wish{{TicketTypeID: types[1], Quantity: 1}}); err != nil || b.ID == ids[0] {
				t.Errorf("same key of another user: %q, %v", b.ID, err)
			}
			if _, err := s.Cancel(t.Context(), ids[0], user); err != nil {
				t.Fatal(err)
			}
			if b, err := s.Create(t.Context(), user, event, key, wishes); err != nil || b.ID != ids[0] || b.Status != domain.Cancelled {
				t.Errorf("after cancelling: %+v, %v", b, err)
			}
		}
	})

	run("no deadlock", func(t *testing.T) {
		event, types := s.onSale(t, 100_000, 100_000)
		together(10, func(i int) {
			user := newID()
			wishes := []domain.Wish{{TicketTypeID: types[i%2], Quantity: 1}, {TicketTypeID: types[1-i%2], Quantity: 2}}
			for range 20 {
				b, err := s.Create(t.Context(), user, event, newID(), wishes)
				if err == nil {
					_, err = s.Cancel(t.Context(), b.ID, user)
				}
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
		s.requireRemaining(t, event, 100_000, 100_000)
	})

	run("cancel and expiry at the same time", func(t *testing.T) {
		event, types := s.onSale(t, 10)
		for range 30 {
			user := newID()
			b := s.book(t, user, event, domain.Wish{TicketTypeID: types[0], Quantity: 2})
			s.makeDue(t, b.ID)
			var cancelErr, expireErr error
			together(2, func(i int) {
				if i == 0 {
					_, cancelErr = s.Cancel(t.Context(), b.ID, user)
				} else {
					expireErr = s.ExpireDue(t.Context())
				}
			})
			if expireErr != nil {
				t.Fatal(expireErr)
			}
			got, err := s.Get(t.Context(), b.ID, user)
			if err != nil {
				t.Fatal(err)
			}
			want, messages := domain.Cancelled, 0
			if cancelErr != nil {
				requireCode(t, "late cancel", cancelErr, apperror.BookingNotCancellable)
				want, messages = domain.Expired, 1
			}
			if got.Status != want || len(s.history(t, b.ID)) != 2 || s.expiredMessages(t, b.ID) != messages {
				t.Fatalf("status %s, want %s; history %v", got.Status, want, s.history(t, b.ID))
			}
			s.requireRemaining(t, event, 10)
		}
	})

	run("expiry in two replicas", func(t *testing.T) {
		event, types := s.onSale(t, 100)
		var ids []string
		for range 60 {
			ids = append(ids, s.book(t, newID(), event, domain.Wish{TicketTypeID: types[0], Quantity: 1}).ID)
		}
		user := newID()
		fresh := s.book(t, user, event, domain.Wish{TicketTypeID: types[0], Quantity: 1})
		s.makeDue(t, ids...)
		other := usecase.New(repository.NewBookings(pg.Open(t, "booking")), time.Minute, slog.New(slog.DiscardHandler))
		together(2, func(i int) {
			if err := []*usecase.Bookings{s.Bookings, other}[i].ExpireDue(t.Context()); err != nil {
				t.Error(err)
			}
		})
		for _, id := range ids {
			if h := s.history(t, id); !slices.Equal(h, []string{">pending_payment by user", "pending_payment>expired by system"}) || s.expiredMessages(t, id) != 1 {
				t.Errorf("history = %v, %d messages", h, s.expiredMessages(t, id))
			}
		}
		if b, err := s.Get(t.Context(), fresh.ID, user); err != nil || b.Status != domain.Pending {
			t.Errorf("a booking that is not due: %+v, %v", b, err)
		}
		s.requireRemaining(t, event, 99)
	})

	run("one broken booking does not block the others", func(t *testing.T) {
		event, types := s.onSale(t, 10, 10)
		broken := s.book(t, newID(), event, domain.Wish{TicketTypeID: types[0], Quantity: 1})
		s.makeDue(t, broken.ID)
		good := s.book(t, newID(), event, domain.Wish{TicketTypeID: types[1], Quantity: 1})
		if _, err := db.Exec(t.Context(), `UPDATE bookings SET expires_at = now() - interval '1 millisecond' WHERE id = $1`, good.ID); err != nil {
			t.Fatal(err)
		}
		setReserved := func(n int) {
			if _, err := db.Exec(t.Context(), `UPDATE ticket_inventory SET reserved = $2 WHERE ticket_type_id = $1`, types[0], n); err != nil {
				t.Fatal(err)
			}
		}
		setReserved(0) // releasing would make it negative
		if err := s.CheckStock(t.Context()); err == nil {
			t.Error("the wrong stock was not noticed")
		}
		if err := s.ExpireDue(t.Context()); err == nil {
			t.Error("the broken booking was not reported")
		}
		s.requireRemaining(t, event, 10, 10)
		setReserved(1)
		if err := s.ExpireDue(t.Context()); err != nil {
			t.Error(err)
		}
		s.requireRemaining(t, event, 10, 10)
	})

	count := func(t *testing.T, sql string, args ...any) (n int) {
		t.Helper()
		if err := db.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	messages := func(t *testing.T, topic, booking string) int {
		return count(t, `SELECT count(*) FROM outbox_events WHERE topic = $1 AND message_key = $2`, topic, booking)
	}
	payFor := func(b domain.Booking) domain.Payment {
		return domain.Payment{ID: newID(), BookingID: b.ID, Amount: b.TotalAmount, Currency: b.Currency}
	}

	run("a paid booking", func(t *testing.T) {
		event, types := s.onSale(t, 10, 10)
		user := newID()
		b := s.book(t, user, event, domain.Wish{TicketTypeID: types[0], Quantity: 1}, domain.Wish{TicketTypeID: types[1], Quantity: 2})
		s.makeDue(t, b.ID) // still pending, so its tickets are still held
		p := payFor(b)
		errs := make([]error, 10)
		together(len(errs), func(i int) { errs[i] = s.Confirm(t.Context(), p) })
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(t.Context(), b.ID, user)
		if err != nil || got.Status != domain.Confirmed || len(got.Tickets) != 3 {
			t.Fatalf("booking = %+v, %v", got, err)
		}
		codes := map[string]bool{}
		perType := map[string]int{}
		for _, ticket := range got.Tickets {
			codes[ticket.Code] = true
			perType[ticket.TicketTypeID]++
			if len(ticket.Code) != 26 {
				t.Errorf("code = %q", ticket.Code)
			}
		}
		if len(codes) != 3 || perType[types[0]] != 1 || perType[types[1]] != 2 {
			t.Errorf("tickets = %+v", got.Tickets)
		}
		s.requireRemaining(t, event, 9, 8)
		if n := count(t, `SELECT sum(sold) FROM ticket_inventory WHERE event_id = $1`, event); n != 3 {
			t.Errorf("sold = %d", n)
		}
		if messages(t, "booking.confirmed", b.ID) != 1 || messages(t, "booking.payment_rejected", b.ID) != 0 {
			t.Error("exactly one booking.confirmed was expected")
		}
		if h := s.history(t, b.ID); !slices.Equal(h, []string{">pending_payment by user", "pending_payment>confirmed by payment"}) {
			t.Errorf("history = %v", h)
		}
		_, err = s.Cancel(t.Context(), b.ID, user)
		requireCode(t, "cancel a paid booking", err, apperror.BookingNotCancellable)
		if err := s.ExpireDue(t.Context()); err != nil {
			t.Error(err)
		}
		// A second payment for the same booking.
		if err := s.Confirm(t.Context(), payFor(b)); err != nil || messages(t, "booking.payment_rejected", b.ID) != 1 {
			t.Errorf("the second payment was not rejected: %v", err)
		}
		if n := count(t, `SELECT count(*) FROM outbox_events o JOIN tickets t ON o.payload::text LIKE '%' || t.code || '%'`); n != 0 {
			t.Error("a ticket code left the service")
		}
	})

	run("payments that are rejected", func(t *testing.T) {
		event, types := s.onSale(t, 10)
		user := newID()
		b := s.book(t, user, event, domain.Wish{TicketTypeID: types[0], Quantity: 1})
		less, foreign := payFor(b), payFor(b)
		less.Amount--
		foreign.Currency = "USD"
		unknown := payFor(domain.Booking{ID: newID(), TotalAmount: 1, Currency: "IDR"})
		for _, p := range []domain.Payment{less, foreign, unknown} {
			before := messages(t, "booking.payment_rejected", p.BookingID)
			if err := s.Confirm(t.Context(), p); err != nil || messages(t, "booking.payment_rejected", p.BookingID) != before+1 {
				t.Errorf("%+v was not rejected: %v", p, err)
			}
		}
		if got, err := s.Get(t.Context(), b.ID, user); err != nil || got.Status != domain.Pending {
			t.Errorf("booking = %+v, %v", got, err)
		}
		if _, err := s.Cancel(t.Context(), b.ID, user); err != nil {
			t.Fatal(err)
		}
		if err := s.Confirm(t.Context(), payFor(b)); err != nil || messages(t, "booking.payment_rejected", b.ID) != 3 {
			t.Errorf("a payment for a cancelled booking was not rejected: %v", err)
		}
		s.requireRemaining(t, event, 10)
	})

	run("payment and expiry at the same time", func(t *testing.T) {
		event, types := s.onSale(t, 100)
		won := map[domain.Status]int{}
		for range 40 {
			user := newID()
			b := s.book(t, user, event, domain.Wish{TicketTypeID: types[0], Quantity: 2})
			s.makeDue(t, b.ID)
			errs := make([]error, 2)
			together(2, func(i int) {
				if i == 0 {
					errs[i] = s.Confirm(t.Context(), payFor(b))
				} else {
					errs[i] = s.ExpireDue(t.Context())
				}
			})
			if err := errors.Join(errs...); err != nil {
				t.Fatal(err)
			}
			got, err := s.Get(t.Context(), b.ID, user)
			if err != nil {
				t.Fatal(err)
			}
			won[got.Status]++
			confirmed, rejected := messages(t, "booking.confirmed", b.ID), messages(t, "booking.payment_rejected", b.ID)
			ok := got.Status == domain.Confirmed && len(got.Tickets) == 2 && confirmed == 1 && rejected == 0 && s.expiredMessages(t, b.ID) == 0
			ok = ok || got.Status == domain.Expired && len(got.Tickets) == 0 && confirmed == 0 && rejected == 1 && s.expiredMessages(t, b.ID) == 1
			if !ok {
				t.Fatalf("status %s, %d tickets, %d confirmed, %d rejected", got.Status, len(got.Tickets), confirmed, rejected)
			}
		}
		t.Logf("results: %v", won)
	})

	run("the audit trail cannot be changed", func(t *testing.T) {
		for _, sql := range []string{`UPDATE booking_transitions SET reason = 'x'`, `DELETE FROM booking_transitions`, `TRUNCATE booking_transitions`} {
			_, err := db.Exec(t.Context(), sql)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Errorf("%s: %v", sql, err)
			}
		}
	})

	run("list", func(t *testing.T) {
		user := newID()
		var want []string
		for range 5 {
			event, types := s.onSale(t, 1)
			want = append(want, s.book(t, user, event, domain.Wish{TicketTypeID: types[0], Quantity: 1}).ID)
		}
		slices.Reverse(want)
		var got []string
		for cursor := ""; ; {
			bookings, next, err := s.List(t.Context(), user, 2, cursor)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range bookings {
				if len(b.Items) != 1 || b.UserID != user {
					t.Errorf("booking = %+v", b)
				}
				got = append(got, b.ID)
			}
			if cursor = next; cursor == "" || len(got) > 10 {
				break
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("listed %v, want %v", got, want)
		}
		_, _, err := s.List(t.Context(), user, 51, "x")
		requireCode(t, "bad parameters", err, apperror.ValidationFailed)
	})
}
