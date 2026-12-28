package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/requestid"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
)

// Confirm implements usecase.Repository.
func (r *Bookings) Confirm(ctx context.Context, p domain.Payment) (domain.Decision, error) {
	var decision domain.Decision
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var status domain.Status
		var paidWith, userID, title, currency string
		var amount int64
		// Expiry and cancellation lock the same row, so only one of them and
		// this one finds the booking pending.
		err := tx.QueryRow(ctx, `
			SELECT status, COALESCE(payment_id::text, ''), user_id, event_title, total_amount, currency
			  FROM bookings WHERE id = $1 FOR UPDATE`, p.BookingID).Scan(&status, &paidWith, &userID, &title, &amount, &currency)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("lock booking: %w", err)
		}
		switch {
		case status == domain.Confirmed && paidWith == p.ID:
			decision = domain.PaymentKnown
			return nil
		case status == domain.Pending && amount == p.Amount && currency == p.Currency:
			decision = domain.PaymentAccepted
			return confirm(ctx, tx, p, userID, title)
		default:
			// Also when the booking is unknown: the money must go back.
			decision = domain.PaymentRejected
			return reject(ctx, tx, p)
		}
	})
	return decision, err
}

func confirm(ctx context.Context, tx pgx.Tx, p domain.Payment, userID, title string) error {
	_, err := tx.Exec(ctx, `
		UPDATE bookings SET status = 'confirmed', payment_id = $2, confirmed_at = now(), updated_at = now() WHERE id = $1`, p.BookingID, p.ID)
	if err != nil {
		return fmt.Errorf("confirm booking: %w", err)
	}
	if _, err := tx.Exec(ctx, insertTransition, p.BookingID, string(domain.Pending), string(domain.Confirmed), "payment", p.ID, "", requestid.FromContext(ctx)); err != nil {
		return fmt.Errorf("record transition: %w", err)
	}
	items, err := itemsOf(ctx, tx, p.BookingID)
	if err != nil {
		return err
	}
	tickets := int32(0)
	for _, item := range items {
		if _, err := tx.Exec(ctx, `UPDATE ticket_inventory SET reserved = reserved - $2, sold = sold + $2 WHERE ticket_type_id = $1`, item.TicketTypeID, item.Quantity); err != nil {
			return fmt.Errorf("sell tickets: %w", err)
		}
		for range item.Quantity {
			if _, err := tx.Exec(ctx, `INSERT INTO tickets (booking_id, ticket_type_id, code) VALUES ($1, $2, $3)`, p.BookingID, item.TicketTypeID, domain.NewTicketCode()); err != nil {
				return fmt.Errorf("issue ticket: %w", err)
			}
			tickets++
		}
	}
	messageID, err := uuid.NewV7()
	if err != nil {
		return err
	}
	return outbox.Write(ctx, tx, outbox.Event{
		ID: messageID.String(), Topic: events.BookingConfirmed, Key: p.BookingID,
		Payload: &eventsv1.BookingConfirmed{
			EventId: messageID.String(), OccurredAt: timestamppb.New(time.Now()), BookingId: p.BookingID, UserId: userID,
			EventTitle: title, TicketCount: tickets, PaymentId: p.ID,
		},
	})
}

func reject(ctx context.Context, tx pgx.Tx, p domain.Payment) error {
	messageID, err := uuid.NewV7()
	if err != nil {
		return err
	}
	return outbox.Write(ctx, tx, outbox.Event{
		ID: messageID.String(), Topic: events.BookingPaymentRejected, Key: p.BookingID,
		Payload: &eventsv1.BookingPaymentRejected{
			EventId: messageID.String(), OccurredAt: timestamppb.New(time.Now()), BookingId: p.BookingID, PaymentId: p.ID,
		},
	})
}
