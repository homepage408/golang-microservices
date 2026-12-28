// Package repository stores the data of payment-service.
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
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/requestid"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/usecase"
)

const (
	oneActiveIndex = "payments_one_active_idx"
	// raceAttempts is for transactions that lost against a new payment for the
	// same booking. The next attempt sees that payment.
	raceAttempts = 3
)

// Payments implements usecase.Repository and usecase.AdminRepository.
type Payments struct{ db *pgxpool.Pool }

// NewPayments returns a repository that uses db.
func NewPayments(db *pgxpool.Pool) *Payments { return &Payments{db} }

const columns = `
	id, booking_id, user_id, amount, currency, provider, COALESCE(provider_ref, ''), COALESCE(checkout_url, ''), status, expires_at,
	COALESCE(received_amount, 0), COALESCE(received_currency, ''), COALESCE(refund_reason, ''), refund_attempts,
	status = 'refund_pending' AND next_refund_at IS NULL `

func scan(row pgx.CollectableRow) (domain.Payment, error) {
	var p domain.Payment
	err := row.Scan(&p.ID, &p.BookingID, &p.UserID, &p.Amount, &p.Currency, &p.Provider, &p.ProviderRef, &p.CheckoutURL, &p.Status, &p.ExpiresAt,
		&p.Received.Amount, &p.Received.Currency, &p.RefundReason, &p.RefundAttempts, &p.RefundStopped)
	p.ExpiresAt = p.ExpiresAt.UTC()
	return p, err
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func query(ctx context.Context, q querier, sql string, args ...any) ([]domain.Payment, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("query payments: %w", err)
	}
	found, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, fmt.Errorf("query payments: %w", err)
	}
	return found, nil
}

func queryOne(ctx context.Context, q querier, sql string, args ...any) (domain.Payment, error) {
	found, err := query(ctx, q, sql, args...)
	if err != nil {
		return domain.Payment{}, err
	}
	if len(found) == 0 {
		return domain.Payment{}, domain.ErrNotFound
	}
	return found[0], nil
}

// transition is one line of the audit trail.
type transition struct {
	from, to                             domain.Status
	actorType, actorID, eventID, comment string
}

func record(ctx context.Context, tx pgx.Tx, paymentID string, t transition) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO payment_transitions (payment_id, from_status, to_status, actor_type, actor_id, provider_event_id, reason, request_id)
		VALUES ($1, NULLIF($2, ''), $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''))`,
		paymentID, string(t.from), string(t.to), t.actorType, t.actorID, t.eventID, t.comment, requestid.FromContext(ctx))
	if err != nil {
		return fmt.Errorf("record transition: %w", err)
	}
	return nil
}

// Open implements usecase.Repository.
func (r *Payments) Open(ctx context.Context, p domain.Payment) (domain.Payment, error) {
	for range raceAttempts {
		var added domain.Payment
		err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
			var err error
			added, err = queryOne(ctx, tx, `
				INSERT INTO payments (booking_id, user_id, amount, currency, provider, expires_at)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (booking_id) WHERE status IN ('pending', 'succeeded', 'review_required') DO NOTHING
				RETURNING `+columns, p.BookingID, p.UserID, p.Amount, p.Currency, p.Provider, p.ExpiresAt)
			if err != nil {
				return err
			}
			return record(ctx, tx, added.ID, transition{to: domain.Pending, actorType: "user", actorID: p.UserID})
		})
		if !errors.Is(err, domain.ErrNotFound) {
			return added, err
		}
		active, err := queryOne(ctx, r.db, `SELECT `+columns+`
			FROM payments WHERE booking_id = $1 AND status IN ('pending', 'succeeded', 'review_required')`, p.BookingID)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			continue // it just failed, so there is room for a new one
		case err != nil:
			return domain.Payment{}, err
		case active.Status != domain.Pending:
			return domain.Payment{}, domain.ErrNotPayable
		}
		return active, nil
	}
	return domain.Payment{}, fmt.Errorf("payments of booking %s keep changing", p.BookingID)
}

// SaveCharge implements usecase.Repository.
func (r *Payments) SaveCharge(ctx context.Context, paymentID string, c usecase.Charge) (domain.Payment, error) {
	p, err := queryOne(ctx, r.db, `
		UPDATE payments SET provider_ref = $2, checkout_url = $3, updated_at = now()
		 WHERE id = $1 AND (provider_ref IS NULL OR provider_ref = $2)
		RETURNING `+columns, paymentID, c.Ref, c.CheckoutURL)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Payment{}, fmt.Errorf("the provider has two charges for payment %s", paymentID)
	}
	return p, err
}

// Settle implements usecase.Repository.
func (r *Payments) Settle(ctx context.Context, paymentID string, result domain.Result, provider string, event *usecase.WebhookEvent) (domain.Change, error) {
	for attempt := 1; ; attempt++ {
		var change domain.Change
		err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
			var err error
			change, err = settle(ctx, tx, paymentID, result, provider, event)
			return err
		})
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == oneActiveIndex && attempt < raceAttempts {
			continue
		}
		if err != nil {
			return domain.Change{}, err
		}
		return change, nil
	}
}

func settle(ctx context.Context, tx pgx.Tx, paymentID string, result domain.Result, provider string, event *usecase.WebhookEvent) (domain.Change, error) {
	// All payments of the booking, always in the same order: which one counts
	// depends on the others. The event is stored after that, because its
	// foreign key locks the payment too, and two events could block each other.
	payments, err := query(ctx, tx, `SELECT `+columns+`
		FROM payments WHERE booking_id = (SELECT booking_id FROM payments WHERE id = $1) ORDER BY id FOR UPDATE`, paymentID)
	if err != nil {
		return domain.Change{}, err
	}
	var p domain.Payment
	otherActive := false
	for _, candidate := range payments {
		if candidate.ID == paymentID {
			p = candidate
			continue
		}
		switch candidate.Status {
		case domain.Pending, domain.Succeeded, domain.ReviewRequired:
			otherActive = true
		}
	}
	if p.ID == "" {
		return domain.Change{}, domain.ErrNotFound
	}

	by := transition{from: p.Status, actorType: "system", comment: "reconciliation"}
	if event != nil {
		isNew, err := addEvent(ctx, tx, provider, event)
		if err != nil || !isNew {
			return domain.Change{}, err
		}
		by.actorType, by.actorID, by.eventID, by.comment = "webhook", provider, event.ID, event.Type
	}
	change, ok := p.Apply(result, otherActive)
	if !ok {
		return domain.Change{}, nil
	}
	by.to = change.To

	paid := result.Outcome == domain.OutcomePaid
	_, err = tx.Exec(ctx, `
		UPDATE payments
		   SET status = $2, updated_at = now(), provider_ref = COALESCE(provider_ref, NULLIF($3, '')),
		       paid_at = CASE WHEN $4 THEN now() END,
		       received_amount = CASE WHEN $4 THEN $5::bigint END, received_currency = CASE WHEN $4 THEN $6 END,
		       refund_reason = NULLIF($7, ''), next_refund_at = CASE WHEN $2 = 'refund_pending' THEN now() END
		 WHERE id = $1`,
		p.ID, string(change.To), result.ProviderRef, paid, result.Received.Amount, result.Received.Currency, string(change.RefundReason))
	if err != nil {
		return domain.Change{}, fmt.Errorf("change payment: %w", err)
	}
	if err := record(ctx, tx, p.ID, by); err != nil {
		return domain.Change{}, err
	}
	if change.To == domain.Succeeded {
		err = publish(ctx, tx, events.PaymentSucceeded, p.BookingID, func(id string, now *timestamppb.Timestamp) proto.Message {
			return &eventsv1.PaymentSucceeded{EventId: id, OccurredAt: now, PaymentId: p.ID, BookingId: p.BookingID, Amount: p.Amount, Currency: p.Currency}
		})
	}
	return change, err
}

// addEvent returns false when the event was handled before.
func addEvent(ctx context.Context, tx pgx.Tx, provider string, event *usecase.WebhookEvent) (bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO payment_webhook_events (provider, provider_event_id, payment_id, event_type, payload)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (provider, provider_event_id) DO NOTHING`,
		provider, event.ID, event.PaymentID, event.Type, event.Payload)
	if err != nil {
		return false, fmt.Errorf("store webhook: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	var same bool
	err = tx.QueryRow(ctx, `
		SELECT payload = $3::jsonb FROM payment_webhook_events WHERE provider = $1 AND provider_event_id = $2`,
		provider, event.ID, event.Payload).Scan(&same)
	if err != nil {
		return false, fmt.Errorf("compare webhook: %w", err)
	}
	if !same {
		return false, domain.ErrEventReused
	}
	return false, nil
}

func publish(ctx context.Context, tx pgx.Tx, topic, bookingID string, payload func(id string, now *timestamppb.Timestamp) proto.Message) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	return outbox.Write(ctx, tx, outbox.Event{
		ID: id.String(), Topic: topic, Key: bookingID, Payload: payload(id.String(), timestamppb.New(time.Now())),
	})
}

// ListOpen implements usecase.Repository.
func (r *Payments) ListOpen(ctx context.Context, age time.Duration, after string, limit int) ([]domain.Payment, error) {
	return query(ctx, r.db, `SELECT `+columns+`
		FROM payments
		WHERE status = 'pending' AND created_at < now() - $1::interval AND ($2 = '' OR id > NULLIF($2, '')::uuid)
		ORDER BY id LIMIT $3`, age, after, limit)
}

// lock returns the payment that an event of the booking talks about.
func lock(ctx context.Context, tx pgx.Tx, paymentID, bookingID string) (p domain.Payment, confirmed bool, err error) {
	p, err = queryOne(ctx, tx, `SELECT `+columns+` FROM payments WHERE id = $1 AND booking_id = $2 FOR UPDATE`, paymentID, bookingID)
	if err != nil {
		return p, false, err
	}
	err = tx.QueryRow(ctx, `SELECT booking_confirmed_at IS NOT NULL FROM payments WHERE id = $1`, paymentID).Scan(&confirmed)
	return p, confirmed, err
}

// startRefund makes a refund due. The caller has locked the payment.
func startRefund(ctx context.Context, tx pgx.Tx, p domain.Payment, reason domain.RefundReason, by transition) error {
	_, err := tx.Exec(ctx, `
		UPDATE payments SET status = 'refund_pending', refund_reason = $2, refund_attempts = 0, next_refund_at = now(), updated_at = now()
		 WHERE id = $1`, p.ID, string(reason))
	if err != nil {
		return fmt.Errorf("start refund: %w", err)
	}
	by.from, by.to = p.Status, domain.RefundPending
	return record(ctx, tx, p.ID, by)
}

// Reject implements usecase.Repository.
func (r *Payments) Reject(ctx context.Context, paymentID, bookingID string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		p, confirmed, err := lock(ctx, tx, paymentID, bookingID)
		switch {
		case err != nil:
			return err
		case p.RefundReason != "":
			return nil // already on its way
		case p.Status != domain.Succeeded || confirmed:
			return domain.ErrConflict
		}
		return startRefund(ctx, tx, p, domain.BookingNotPayable, transition{actorType: "system", actorID: "booking-service"})
	})
}

// MarkConfirmed implements usecase.Repository.
func (r *Payments) MarkConfirmed(ctx context.Context, paymentID, bookingID string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		p, confirmed, err := lock(ctx, tx, paymentID, bookingID)
		switch {
		case err != nil:
			return err
		case confirmed:
			return nil
		case p.Status != domain.Succeeded:
			return domain.ErrConflict
		}
		if _, err := tx.Exec(ctx, `UPDATE payments SET booking_confirmed_at = now(), updated_at = now() WHERE id = $1`, paymentID); err != nil {
			return fmt.Errorf("mark payment as confirmed: %w", err)
		}
		return nil
	})
}

// ClaimRefund implements usecase.Repository.
func (r *Payments) ClaimRefund(ctx context.Context, lease time.Duration) (domain.Payment, error) {
	return queryOne(ctx, r.db, `
		UPDATE payments SET refund_attempts = refund_attempts + 1, next_refund_at = now() + $1::interval, updated_at = now()
		 WHERE id = (SELECT id FROM payments WHERE status = 'refund_pending' AND next_refund_at <= now()
		              ORDER BY next_refund_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+columns, lease)
}

// FinishRefund implements usecase.Repository.
func (r *Payments) FinishRefund(ctx context.Context, paymentID string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		p, err := queryOne(ctx, tx, `
			UPDATE payments SET status = 'refunded', refunded_at = now(), next_refund_at = NULL, updated_at = now()
			 WHERE id = $1 AND status = 'refund_pending' RETURNING `+columns, paymentID)
		if errors.Is(err, domain.ErrNotFound) {
			return nil // another worker was faster
		}
		if err != nil {
			return err
		}
		if err := record(ctx, tx, p.ID, transition{from: domain.RefundPending, to: domain.Refunded, actorType: "system"}); err != nil {
			return err
		}
		return publish(ctx, tx, events.PaymentRefunded, p.BookingID, func(id string, now *timestamppb.Timestamp) proto.Message {
			return &eventsv1.PaymentRefunded{
				EventId: id, OccurredAt: now, PaymentId: p.ID, BookingId: p.BookingID, UserId: p.UserID,
				Amount: p.Received.Amount, Currency: p.Received.Currency,
			}
		})
	})
}

// PostponeRefund implements usecase.Repository.
func (r *Payments) PostponeRefund(ctx context.Context, paymentID string, wait time.Duration) error {
	_, err := r.db.Exec(ctx, `
		UPDATE payments SET next_refund_at = CASE WHEN $2::interval > interval '0' THEN now() + $2::interval END, updated_at = now()
		 WHERE id = $1 AND status = 'refund_pending'`, paymentID, wait)
	if err != nil {
		return fmt.Errorf("postpone refund: %w", err)
	}
	return nil
}

// Problems implements usecase.Repository.
func (r *Payments) Problems(ctx context.Context, age time.Duration) ([]domain.Problem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, booking_id, status FROM payments
		 WHERE paid_at < now() - $1::interval AND status = 'succeeded' AND booking_confirmed_at IS NULL
		UNION ALL
		SELECT id, booking_id, status FROM payments WHERE status = 'refund_pending' AND next_refund_at IS NULL
		UNION ALL
		SELECT id, booking_id, status FROM payments WHERE status = 'review_required'
		LIMIT 100`, age)
	if err != nil {
		return nil, fmt.Errorf("query problems: %w", err)
	}
	problems, err := pgx.CollectRows(rows, pgx.RowToStructByPos[domain.Problem])
	if err != nil {
		return nil, fmt.Errorf("query problems: %w", err)
	}
	return problems, nil
}

// ByID implements usecase.AdminRepository.
func (r *Payments) ByID(ctx context.Context, paymentID string) (domain.Payment, error) {
	return queryOne(ctx, r.db, `SELECT `+columns+` FROM payments WHERE id = $1`, paymentID)
}

// RetryRefund implements usecase.AdminRepository.
func (r *Payments) RetryRefund(ctx context.Context, paymentID string, by usecase.Operator) error {
	return r.byOperator(ctx, paymentID, by, func(p domain.Payment) (domain.RefundReason, bool) {
		return p.RefundReason, p.RefundStopped
	})
}

// RefundReviewed implements usecase.AdminRepository.
func (r *Payments) RefundReviewed(ctx context.Context, paymentID string, by usecase.Operator) error {
	return r.byOperator(ctx, paymentID, by, func(p domain.Payment) (domain.RefundReason, bool) {
		return domain.AmountMismatch, p.Status == domain.ReviewRequired
	})
}

func (r *Payments) byOperator(ctx context.Context, paymentID string, by usecase.Operator, allowed func(domain.Payment) (domain.RefundReason, bool)) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		p, err := queryOne(ctx, tx, `SELECT `+columns+` FROM payments WHERE id = $1 FOR UPDATE`, paymentID)
		if err != nil {
			return err
		}
		reason, ok := allowed(p)
		if !ok {
			return domain.ErrConflict
		}
		return startRefund(ctx, tx, p, reason, transition{actorType: "admin", actorID: by.Name, comment: by.Reason})
	})
}
