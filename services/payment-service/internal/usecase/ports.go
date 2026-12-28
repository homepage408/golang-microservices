package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
)

// Errors returned by providers.
var (
	ErrInvalidSignature = errors.New("signature is not valid")
	ErrMalformed        = errors.New("webhook is malformed")
	// ErrUnknownCharge means that the provider never got the charge.
	ErrUnknownCharge = errors.New("provider does not know the charge")
	// ErrRefundProcessing means that the provider accepted the refund, but did
	// not finish it yet.
	ErrRefundProcessing = errors.New("refund is still being processed")
)

// PaymentProvider collects and returns the money. Every call uses the payment
// ID as reference and idempotency key, so repeating it is safe.
type PaymentProvider interface {
	// Name is stored with each payment and part of the webhook URL.
	Name() string
	CreateCharge(ctx context.Context, p domain.Payment) (Charge, error)
	// GetCharge returns ErrUnknownCharge when there is none.
	GetCharge(ctx context.Context, paymentID string) (domain.Result, error)
	// Refund returns nil only when the money is on its way back.
	Refund(ctx context.Context, p domain.Payment) error
	// VerifyWebhook returns ErrInvalidSignature or ErrMalformed. It must not
	// read anything from a body whose signature is wrong.
	VerifyWebhook(timestamp, signature string, body []byte) (WebhookEvent, error)
}

// Charge is a bill at the provider.
type Charge struct {
	Ref         string
	CheckoutURL string
}

// WebhookEvent is a verified message of the provider.
type WebhookEvent struct {
	ID        string
	Type      string
	PaymentID string
	Result    domain.Result
	// Payload is the body, which is valid JSON.
	Payload []byte
}

// Bookings knows what a booking costs.
type Bookings interface {
	// Payable returns an application error when the user cannot pay for it.
	Payable(ctx context.Context, bookingID string) (Payable, error)
}

// Payable is a booking that is waiting for its payment.
type Payable struct {
	Amount    int64
	Currency  string
	ExpiresAt time.Time
}

// Operator is a person who uses the admin commands.
type Operator struct{ Name, Reason string }

// Repository stores payments. Every change of a status is recorded in the same
// transaction.
type Repository interface {
	// Open returns the open payment of the booking. It adds p when there is
	// none, and returns ErrNotPayable when the booking is already paid.
	Open(ctx context.Context, p domain.Payment) (domain.Payment, error)
	SaveCharge(ctx context.Context, paymentID string, c Charge) (domain.Payment, error)
	// Settle applies a result. event is nil when it does not come from a
	// webhook. The change is empty when there was none.
	Settle(ctx context.Context, paymentID string, r domain.Result, provider string, event *WebhookEvent) (domain.Change, error)
	// ListOpen returns open payments older than age, ordered by ID and starting
	// behind the ID after.
	ListOpen(ctx context.Context, age time.Duration, after string, limit int) ([]domain.Payment, error)
	// Reject starts the refund of a payment that the booking did not accept.
	// Repeating it does nothing. It returns ErrNotFound or ErrConflict.
	Reject(ctx context.Context, paymentID, bookingID string) error
	// MarkConfirmed records that the tickets were issued, with the same rules.
	MarkConfirmed(ctx context.Context, paymentID, bookingID string) error
	// ClaimRefund returns a due refund and hides it for the duration of lease,
	// or returns ErrNotFound.
	ClaimRefund(ctx context.Context, lease time.Duration) (domain.Payment, error)
	FinishRefund(ctx context.Context, paymentID string) error
	// PostponeRefund plans the next attempt, or stops the refund when wait is 0.
	PostponeRefund(ctx context.Context, paymentID string, wait time.Duration) error
	// Problems returns the payments that got neither tickets nor a refund.
	Problems(ctx context.Context, age time.Duration) ([]domain.Problem, error)
}

// AdminRepository is only used by the admin command.
type AdminRepository interface {
	ByID(ctx context.Context, paymentID string) (domain.Payment, error)
	// RetryRefund continues a refund that was stopped, or returns ErrConflict.
	RetryRefund(ctx context.Context, paymentID string, by Operator) error
	// RefundReviewed refunds a payment in review, or returns ErrConflict.
	RefundReviewed(ctx context.Context, paymentID string, by Operator) error
}
