// Package usecase holds the business logic of payment-service.
package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/backoff"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
)

const (
	// minTimeLeft keeps users from paying for a booking that ends while they
	// type.
	minTimeLeft = time.Minute
	// reconcileAge leaves the webhook some time to arrive first.
	reconcileAge   = 30 * time.Second
	reconcileBatch = 100
	// unsettledAge is how long tickets or a refund may take before somebody
	// has to look.
	unsettledAge = 15 * time.Minute

	// refundLease must be longer than one call to the provider.
	refundLease       = time.Minute
	maxRefundAttempts = 10
	minRefundPause    = 30 * time.Second
	maxRefundPause    = time.Hour
)

// Payments implements the use cases of the service.
type Payments struct {
	repo     Repository
	provider PaymentProvider
	bookings Bookings
	log      *slog.Logger
}

// New returns the use cases.
func New(repo Repository, provider PaymentProvider, bookings Bookings, log *slog.Logger) *Payments {
	return &Payments{repo, provider, bookings, log}
}

// Create returns a payment with a page where the user can pay. While one is
// open, repeating the request returns the same one.
func (s *Payments) Create(ctx context.Context, userID, bookingID string) (domain.Payment, error) {
	booking, err := s.bookings.Payable(ctx, bookingID)
	if err != nil {
		return domain.Payment{}, err
	}
	if time.Until(booking.ExpiresAt) < minTimeLeft {
		return domain.Payment{}, apperror.New(apperror.BookingNotPayable)
	}
	// Stored before the provider is called. Otherwise money could arrive for a
	// payment that nobody knows.
	p, err := s.repo.Open(ctx, domain.Payment{
		BookingID: bookingID, UserID: userID, Amount: booking.Amount, Currency: booking.Currency,
		Provider: s.provider.Name(), ExpiresAt: booking.ExpiresAt,
	})
	if errors.Is(err, domain.ErrNotPayable) {
		return domain.Payment{}, apperror.New(apperror.BookingNotPayable)
	}
	if err != nil || p.CheckoutURL != "" {
		return p, err
	}
	charge, err := s.provider.CreateCharge(ctx, p)
	if err != nil {
		return domain.Payment{}, apperror.Wrap(apperror.ServiceUnavailable, fmt.Errorf("create charge for payment %s: %w", p.ID, err))
	}
	p, err = s.repo.SaveCharge(ctx, p.ID, charge)
	if err != nil {
		return domain.Payment{}, err
	}
	s.log.InfoContext(ctx, "payment created", "payment_id", p.ID, "booking_id", bookingID, "user_id", userID)
	return p, nil
}

// Webhook handles a message of the provider. When it returns nil, the message
// is stored and does not have to be sent again.
func (s *Payments) Webhook(ctx context.Context, provider, timestamp, signature string, body []byte) error {
	if provider != s.provider.Name() {
		return apperror.New(apperror.NotFound)
	}
	event, err := s.provider.VerifyWebhook(timestamp, signature, body)
	switch {
	case errors.Is(err, ErrInvalidSignature):
		s.log.WarnContext(ctx, "webhook with an invalid signature", "event", "webhook_rejected")
		return apperror.New(apperror.InvalidSignature)
	case errors.Is(err, ErrMalformed):
		s.log.ErrorContext(ctx, "signed webhook cannot be read", "error", err)
		return apperror.Invalid(apperror.Field{Name: "body", Reason: "malformed"})
	case err != nil:
		return err
	}
	log := s.log.With("payment_id", event.PaymentID, "provider_event_id", event.ID)
	if event.Result.Outcome == domain.OutcomeUnknown {
		log.WarnContext(ctx, "webhook of an unknown type ignored", "type", event.Type)
		return nil
	}
	change, err := s.repo.Settle(ctx, event.PaymentID, event.Result, provider, &event)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		log.ErrorContext(ctx, "webhook for an unknown payment")
		return apperror.New(apperror.NotFound)
	case errors.Is(err, domain.ErrEventReused):
		log.ErrorContext(ctx, "webhook ignored", "error", err)
		return nil
	case err != nil:
		return err
	}
	s.logChange(ctx, log, change, "webhook")
	return nil
}

func (s *Payments) logChange(ctx context.Context, log *slog.Logger, change domain.Change, source string) {
	level := slog.LevelInfo
	switch change.To {
	case "":
		return
	case domain.ReviewRequired:
		level = slog.LevelError
	case domain.RefundPending:
		level = slog.LevelWarn
	}
	log.Log(ctx, level, "payment changed", "status", change.To, "refund_reason", change.RefundReason, "source", source)
}

// Rejected starts a refund, because the booking did not accept the payment.
func (s *Payments) Rejected(ctx context.Context, paymentID, bookingID string) error {
	return s.repo.Reject(ctx, paymentID, bookingID)
}

// Confirmed records that the user got the tickets.
func (s *Payments) Confirmed(ctx context.Context, paymentID, bookingID string) error {
	return s.repo.MarkConfirmed(ctx, paymentID, bookingID)
}

// Reconcile asks the provider about open payments, in case a webhook got lost.
// One that cannot be checked does not keep the others waiting.
func (s *Payments) Reconcile(ctx context.Context) error {
	var errs []error
	for after := ""; ctx.Err() == nil; {
		open, err := s.repo.ListOpen(ctx, reconcileAge, after, reconcileBatch)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, p := range open {
			if ctx.Err() != nil {
				break
			}
			if err := s.reconcile(ctx, p); err != nil {
				errs = append(errs, fmt.Errorf("payment %s: %w", p.ID, err))
			}
			after = p.ID
		}
		if len(open) < reconcileBatch {
			break
		}
	}
	return errors.Join(errs...)
}

func (s *Payments) reconcile(ctx context.Context, p domain.Payment) error {
	result, err := s.provider.GetCharge(ctx, p.ID)
	if errors.Is(err, ErrUnknownCharge) {
		if time.Now().Before(p.ExpiresAt) {
			return nil // the next request of the user creates it
		}
		result = domain.Result{Outcome: domain.OutcomeExpired}
	} else if err != nil {
		return err
	}
	log := s.log.With("payment_id", p.ID)
	switch result.Outcome {
	case domain.OutcomeOpen:
		// Also after the booking has ended: as long as the provider takes
		// money, the payment has to be watched.
		return nil
	case domain.OutcomeUnknown:
		log.WarnContext(ctx, "the provider reports an unknown status")
		return nil
	}
	change, err := s.repo.Settle(ctx, p.ID, result, s.provider.Name(), nil)
	if err != nil {
		return err
	}
	s.logChange(ctx, log, change, "reconciliation")
	return nil
}

// RefundDue sends back all money that is due. A failed refund is tried again
// later, and does not keep the others waiting.
func (s *Payments) RefundDue(ctx context.Context) error {
	for ctx.Err() == nil {
		p, err := s.repo.ClaimRefund(ctx, refundLease)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.refund(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// refund does not hold a transaction while the provider is busy. When the
// result cannot be stored, the lease ends and the same refund is sent again,
// which the provider recognizes.
func (s *Payments) refund(ctx context.Context, p domain.Payment) error {
	log := s.log.With("payment_id", p.ID, "booking_id", p.BookingID, "attempt", p.RefundAttempts)
	err := s.provider.Refund(ctx, p)
	if ctx.Err() != nil {
		return nil // shutting down says nothing about the refund
	}
	if err == nil {
		if err := s.repo.FinishRefund(ctx, p.ID); err != nil {
			return err
		}
		log.InfoContext(ctx, "payment refunded", "reason", p.RefundReason)
		return nil
	}
	if p.RefundAttempts >= maxRefundAttempts {
		log.ErrorContext(ctx, "refund stopped, an operator has to continue it", "error", err)
		return s.repo.PostponeRefund(ctx, p.ID, 0)
	}
	log.WarnContext(ctx, "refund failed, trying again later", "error", err)
	return s.repo.PostponeRefund(ctx, p.ID, backoff.Delay(p.RefundAttempts, minRefundPause, maxRefundPause))
}

// CheckProblems fails when somebody paid and got neither tickets nor a refund.
func (s *Payments) CheckProblems(ctx context.Context) error {
	problems, err := s.repo.Problems(ctx, unsettledAge)
	if err != nil {
		return err
	}
	for _, p := range problems {
		s.log.ErrorContext(ctx, "payment needs attention", "payment_id", p.PaymentID, "booking_id", p.BookingID, "status", p.Status)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d payments have neither tickets nor a refund", len(problems))
	}
	return nil
}
