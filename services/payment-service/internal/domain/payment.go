// Package domain holds the entities and rules of payment-service.
package domain

import (
	"errors"
	"time"
)

// Errors returned by repositories.
var (
	ErrNotFound = errors.New("not found")
	// ErrNotPayable means that the booking is already paid for.
	ErrNotPayable = errors.New("booking is already paid")
	// ErrEventReused means that the provider sent an event ID twice with
	// different content.
	ErrEventReused = errors.New("webhook event ID was used for other content")
	// ErrConflict means that an event does not fit the state of the payment.
	// Trying again cannot help.
	ErrConflict = errors.New("payment is in another state")
)

// Status is the state of a payment.
type Status string

// Known states.
const (
	Pending        Status = "pending"
	Succeeded      Status = "succeeded"
	Failed         Status = "failed"
	Expired        Status = "expired"
	ReviewRequired Status = "review_required"
	RefundPending  Status = "refund_pending"
	Refunded       Status = "refunded"
)

// RefundReason explains why money goes back.
type RefundReason string

// Known reasons.
const (
	BookingNotPayable RefundReason = "booking_not_payable"
	DuplicatePayment  RefundReason = "duplicate_payment"
	AmountMismatch    RefundReason = "amount_mismatch"
)

// Payment is one attempt to pay for a booking.
type Payment struct {
	ID          string
	BookingID   string
	UserID      string
	Amount      int64
	Currency    string
	Provider    string
	ProviderRef string
	CheckoutURL string
	Status      Status
	ExpiresAt   time.Time
	// Received is zero until money arrived.
	Received       Money
	RefundReason   RefundReason
	RefundAttempts int
	// RefundStopped means that only an operator can continue the refund.
	RefundStopped bool
}

// Money is an amount in the smallest unit of its currency.
type Money struct {
	Amount   int64
	Currency string
}

// Outcome is what the provider says about a payment.
type Outcome int

// Everything that is not listed here is OutcomeUnknown, and changes nothing.
const (
	OutcomeUnknown Outcome = iota
	// OutcomeOpen means that the user can still pay.
	OutcomeOpen
	OutcomePaid
	OutcomeFailed
	// OutcomeExpired means that the user did not pay and no longer can.
	OutcomeExpired
)

// Result is a report of the provider.
type Result struct {
	Outcome     Outcome
	ProviderRef string
	// Received is only set for OutcomePaid.
	Received Money
}

// Change is what a result does to a payment.
type Change struct {
	To           Status
	RefundReason RefundReason
}

// Apply decides what r does to p. otherActive says whether the booking has
// another payment that is open or paid. Results can arrive late, repeatedly and
// in any order. ok is false when nothing changes.
func (p Payment) Apply(r Result, otherActive bool) (c Change, ok bool) {
	switch p.Status {
	case Pending, Failed, Expired:
	default:
		return Change{}, false // the money is already accounted for
	}
	switch r.Outcome {
	case OutcomePaid:
		switch {
		case otherActive:
			return Change{RefundPending, DuplicatePayment}, true
		case r.Received != Money{p.Amount, p.Currency}:
			return Change{To: ReviewRequired}, true
		}
		return Change{To: Succeeded}, true
	case OutcomeFailed:
		return Change{To: Failed}, p.Status == Pending
	case OutcomeExpired:
		return Change{To: Expired}, p.Status == Pending
	}
	return Change{}, false
}

// Problem is a payment that needs an operator.
type Problem struct {
	PaymentID string
	BookingID string
	Status    Status
}
