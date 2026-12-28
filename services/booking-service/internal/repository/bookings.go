// Package repository stores the data of booking-service.
//
// Every transaction locks the booking first and then its stock in the order of
// ticket_type_id. Otherwise two of them could wait for each other forever.
package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/requestid"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
)

const onePendingIndex = "bookings_one_pending_idx"

// Bookings implements usecase.Repository.
type Bookings struct{ db *pgxpool.Pool }

// NewBookings returns a repository that uses db.
func NewBookings(db *pgxpool.Pool) *Bookings { return &Bookings{db} }

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// actor is who changed a status, for the audit trail.
type actor struct {
	kind, id, reason string
}

const insertTransition = `
	INSERT INTO booking_transitions (booking_id, from_status, to_status, actor_type, actor_id, reason, request_id)
	VALUES ($1, NULLIF($2, ''), $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''))`

// Create implements usecase.Repository. The stock is popular, so it is locked
// last and together with everything that remains to be written.
func (r *Bookings) Create(ctx context.Context, o domain.Order, hold time.Duration) (domain.Booking, error) {
	var b domain.Booking
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var err error
		if b, err = price(ctx, tx, o); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO bookings (user_id, event_id, event_title, total_amount, currency, idempotency_key, request_hash, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, now() + $8::interval)
			ON CONFLICT ON CONSTRAINT bookings_idempotency_key DO NOTHING
			RETURNING id, status, expires_at`,
			b.UserID, b.EventID, b.EventTitle, b.TotalAmount, b.Currency, o.IdempotencyKey, b.RequestHash, hold,
		).Scan(&b.ID, &b.Status, &b.ExpiresAt)
		var pgErr *pgconn.PgError
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return domain.ErrKeyUsed
		case errors.As(err, &pgErr) && pgErr.ConstraintName == onePendingIndex:
			return domain.ErrPendingExists
		case err != nil:
			return fmt.Errorf("add booking: %w", err)
		}
		return reserve(ctx, tx, b)
	})
	if err != nil {
		return domain.Booking{}, err
	}
	b.ExpiresAt = b.ExpiresAt.UTC()
	return b, nil
}

// price fills in what the user does not decide. It also turns away requests that
// have no chance, without making them wait for the lock on the stock. Whether
// there really are enough tickets is decided in reserve.
func price(ctx context.Context, q querier, o domain.Order) (domain.Booking, error) {
	b := domain.Booking{UserID: o.UserID, EventID: o.EventID, RequestHash: o.Hash()}
	ids := make([]string, len(o.Wishes))
	for i, w := range o.Wishes {
		ids[i] = w.TicketTypeID
	}
	rows, err := q.Query(ctx, `
		SELECT ticket_type_id, name, price_amount, event_title, currency,
		       now() >= sales_start_at AND now() < sales_end_at, total - reserved - sold
		  FROM ticket_inventory WHERE event_id = $1 AND ticket_type_id = ANY($2::uuid[]) ORDER BY ticket_type_id`, o.EventID, ids)
	if err != nil {
		return b, fmt.Errorf("read prices: %w", err)
	}
	var item domain.Item
	var onSale, enough = false, true
	var remaining int32
	_, err = pgx.ForEachRow(rows, []any{&item.TicketTypeID, &item.Name, &item.UnitPrice, &b.EventTitle, &b.Currency, &onSale, &remaining}, func() error {
		// Both lists have the same order. When a type is missing, this is
		// refused below.
		item.Quantity = o.Wishes[len(b.Items)].Quantity
		enough = enough && onSale && remaining >= item.Quantity
		b.TotalAmount += item.UnitPrice * int64(item.Quantity)
		b.Items = append(b.Items, item)
		return nil
	})
	if err != nil {
		return b, fmt.Errorf("read prices: %w", err)
	}
	if !enough || len(b.Items) != len(o.Wishes) {
		return b, domain.ErrUnavailable
	}
	return b, nil
}

// reserve holds the tickets of a new booking. Everything is sent at once, so
// that the stock is locked for as short as possible.
func reserve(ctx context.Context, tx pgx.Tx, b domain.Booking) error {
	batch := &pgx.Batch{}
	for _, item := range b.Items {
		batch.Queue(`
			UPDATE ticket_inventory SET reserved = reserved + $1
			 WHERE ticket_type_id = $2 AND event_id = $3
			   AND now() >= sales_start_at AND now() < sales_end_at
			   AND total - reserved - sold >= $1`, item.Quantity, item.TicketTypeID, b.EventID)
	}
	for _, item := range b.Items {
		batch.Queue(`INSERT INTO booking_items (booking_id, ticket_type_id, quantity, unit_price) VALUES ($1, $2, $3, $4)`,
			b.ID, item.TicketTypeID, item.Quantity, item.UnitPrice)
	}
	batch.Queue(insertTransition, b.ID, "", string(b.Status), "user", b.UserID, "", requestid.FromContext(ctx))

	results := tx.SendBatch(ctx, batch)
	for i := range batch.Len() {
		tag, err := results.Exec()
		if err != nil {
			return errors.Join(fmt.Errorf("reserve tickets: %w", err), results.Close())
		}
		if i < len(b.Items) && tag.RowsAffected() != 1 {
			return errors.Join(domain.ErrUnavailable, results.Close())
		}
	}
	return results.Close()
}

// end changes the status of a pending booking that tx has locked, releases its
// tickets and records who did it.
func end(ctx context.Context, tx pgx.Tx, id string, to domain.Status, by actor) error {
	tag, err := tx.Exec(ctx, `UPDATE bookings SET status = $2, updated_at = now() WHERE id = $1 AND status = 'pending_payment'`, id, string(to))
	if err != nil {
		return fmt.Errorf("change status: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrNotPending
	}
	if _, err := tx.Exec(ctx, insertTransition, id, string(domain.Pending), string(to), by.kind, by.id, by.reason, requestid.FromContext(ctx)); err != nil {
		return fmt.Errorf("record transition: %w", err)
	}
	items, err := itemsOf(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, item := range items {
		if _, err := tx.Exec(ctx, `UPDATE ticket_inventory SET reserved = reserved - $2 WHERE ticket_type_id = $1`, item.TicketTypeID, item.Quantity); err != nil {
			return fmt.Errorf("release tickets: %w", err)
		}
	}
	return nil
}

// itemsOf returns the tickets of a booking in the order for locking the stock.
func itemsOf(ctx context.Context, q querier, id string) ([]domain.Wish, error) {
	rows, err := q.Query(ctx, `SELECT ticket_type_id, quantity FROM booking_items WHERE booking_id = $1 ORDER BY ticket_type_id`, id)
	if err != nil {
		return nil, fmt.Errorf("read items: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[domain.Wish])
	if err != nil {
		return nil, fmt.Errorf("read items: %w", err)
	}
	return items, nil
}

// Cancel implements usecase.Repository.
func (r *Bookings) Cancel(ctx context.Context, id, userID string) (domain.Booking, error) {
	var b domain.Booking
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var locked string
		err := tx.QueryRow(ctx, `SELECT id FROM bookings WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, userID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock booking: %w", err)
		}
		if err := end(ctx, tx, id, domain.Cancelled, actor{kind: "user", id: userID}); err != nil {
			return err
		}
		b, err = byID(ctx, tx, id, userID)
		return err
	})
	if err != nil {
		return domain.Booking{}, err
	}
	return b, nil
}

// ExpireNext implements usecase.Repository. Replicas skip each other's rows.
func (r *Bookings) ExpireNext(ctx context.Context, skip []string) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var userID, title string
		var now time.Time
		// A nil slice would become NULL, which matches nothing.
		err := tx.QueryRow(ctx, `
			SELECT id, user_id, event_title, now() FROM bookings
			 WHERE status = 'pending_payment' AND expires_at < now() AND id <> ALL($1::uuid[])
			 ORDER BY expires_at LIMIT 1 FOR UPDATE SKIP LOCKED`, append([]string{}, skip...)).Scan(&id, &userID, &title, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find unpaid booking: %w", err)
		}
		if err := end(ctx, tx, id, domain.Expired, actor{kind: "system", reason: "not paid in time"}); err != nil {
			return err
		}
		messageID, err := uuid.NewV7()
		if err != nil {
			return err
		}
		return outbox.Write(ctx, tx, outbox.Event{
			ID: messageID.String(), Topic: events.BookingExpired, Key: id,
			Payload: &eventsv1.BookingExpired{
				EventId: messageID.String(), OccurredAt: timestamppb.New(now), BookingId: id, UserId: userID, EventTitle: title,
			},
		})
	})
	return id, err
}

const selectBooking = `
	SELECT id, user_id, event_id, event_title, status, total_amount, currency, expires_at, request_hash FROM bookings `

func scanBooking(row pgx.CollectableRow) (domain.Booking, error) {
	var b domain.Booking
	err := row.Scan(&b.ID, &b.UserID, &b.EventID, &b.EventTitle, &b.Status, &b.TotalAmount, &b.Currency, &b.ExpiresAt, &b.RequestHash)
	b.ExpiresAt = b.ExpiresAt.UTC()
	return b, err
}

// load runs a query for bookings and adds their items.
func load(ctx context.Context, q querier, sql string, args ...any) ([]domain.Booking, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("query bookings: %w", err)
	}
	found, err := pgx.CollectRows(rows, scanBooking)
	if err != nil {
		return nil, fmt.Errorf("query bookings: %w", err)
	}
	if len(found) == 0 {
		return nil, nil
	}
	ids, index := make([]string, len(found)), make(map[string]int, len(found))
	for i, b := range found {
		ids[i], index[b.ID] = b.ID, i
	}
	rows, err = q.Query(ctx, `
		SELECT bi.booking_id, bi.ticket_type_id, i.name, bi.quantity, bi.unit_price
		  FROM booking_items bi JOIN ticket_inventory i USING (ticket_type_id)
		 WHERE bi.booking_id = ANY($1::uuid[]) ORDER BY bi.ticket_type_id`, ids)
	if err != nil {
		return nil, fmt.Errorf("query items: %w", err)
	}
	var bookingID string
	var item domain.Item
	_, err = pgx.ForEachRow(rows, []any{&bookingID, &item.TicketTypeID, &item.Name, &item.Quantity, &item.UnitPrice}, func() error {
		b := &found[index[bookingID]]
		b.Items = append(b.Items, item)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("query items: %w", err)
	}
	return found, nil
}

// one adds the tickets to the only booking in found.
func one(ctx context.Context, q querier, found []domain.Booking, err error) (domain.Booking, error) {
	if err != nil {
		return domain.Booking{}, err
	}
	if len(found) == 0 {
		return domain.Booking{}, domain.ErrNotFound
	}
	b := found[0]
	rows, err := q.Query(ctx, `SELECT id, ticket_type_id, code FROM tickets WHERE booking_id = $1 ORDER BY id`, b.ID)
	if err != nil {
		return domain.Booking{}, fmt.Errorf("query tickets: %w", err)
	}
	if b.Tickets, err = pgx.CollectRows(rows, pgx.RowToStructByPos[domain.Ticket]); err != nil {
		return domain.Booking{}, fmt.Errorf("query tickets: %w", err)
	}
	return b, nil
}

func byID(ctx context.Context, q querier, id, userID string) (domain.Booking, error) {
	found, err := load(ctx, q, selectBooking+`WHERE id = $1 AND user_id = $2`, id, userID)
	return one(ctx, q, found, err)
}

// ByID implements usecase.Repository.
func (r *Bookings) ByID(ctx context.Context, id, userID string) (domain.Booking, error) {
	return byID(ctx, r.db, id, userID)
}

// ByKey implements usecase.Repository.
func (r *Bookings) ByKey(ctx context.Context, userID, key string) (domain.Booking, error) {
	found, err := load(ctx, r.db, selectBooking+`WHERE user_id = $1 AND idempotency_key = $2`, userID, key)
	return one(ctx, r.db, found, err)
}

// ListByUser implements usecase.Repository.
func (r *Bookings) ListByUser(ctx context.Context, userID, after string, limit int) ([]domain.Booking, error) {
	return load(ctx, r.db, selectBooking+`
		WHERE user_id = $1 AND ($2 = '' OR id < NULLIF($2, '')::uuid) ORDER BY id DESC LIMIT $3`, userID, after, limit)
}
