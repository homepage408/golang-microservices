// Package consumer handles the events that payment-service listens to.
package consumer

import (
	"context"
	"errors"

	"github.com/google/uuid"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
)

// Payments learns what became of a payment. Doing it twice must be harmless.
type Payments interface {
	Confirmed(ctx context.Context, paymentID, bookingID string) error
	Rejected(ctx context.Context, paymentID, bookingID string) error
}

// BookingConfirmed records that the tickets of a payment were issued.
func BookingConfirmed(payments Payments) kafkax.Handler {
	return func(ctx context.Context, m kafkax.Message) error {
		var e eventsv1.BookingConfirmed
		if err := kafkax.Decode(m, &e); err != nil {
			return err
		}
		return handle(ctx, e.GetPaymentId(), e.GetBookingId(), payments.Confirmed)
	}
}

// BookingPaymentRejected starts a refund.
func BookingPaymentRejected(payments Payments) kafkax.Handler {
	return func(ctx context.Context, m kafkax.Message) error {
		var e eventsv1.BookingPaymentRejected
		if err := kafkax.Decode(m, &e); err != nil {
			return err
		}
		return handle(ctx, e.GetPaymentId(), e.GetBookingId(), payments.Rejected)
	}
}

func handle(ctx context.Context, paymentID, bookingID string, do func(ctx context.Context, paymentID, bookingID string) error) error {
	if uuid.Validate(paymentID) != nil || uuid.Validate(bookingID) != nil {
		return kafkax.Permanent("payment_id or booking_id is not a UUID")
	}
	err := do(ctx, paymentID, bookingID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return kafkax.Permanent("the booking has no such payment")
	case errors.Is(err, domain.ErrConflict):
		return kafkax.Permanent("the payment is in another state")
	}
	return err
}
