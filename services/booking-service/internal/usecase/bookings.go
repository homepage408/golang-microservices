// Package usecase holds the business logic of booking-service.
package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
)

// Repository stores bookings and stock. A booking that belongs to somebody else
// is domain.ErrNotFound.
type Repository interface {
	// Create stores the booking and holds its tickets, or does nothing and
	// returns ErrUnavailable, ErrPendingExists or ErrKeyUsed.
	Create(ctx context.Context, o domain.Order, hold time.Duration) (domain.Booking, error)
	ByKey(ctx context.Context, userID, key string) (domain.Booking, error)
	ByID(ctx context.Context, id, userID string) (domain.Booking, error)
	// ListByUser returns up to limit bookings before the ID after, the newest
	// first. An empty after starts with the newest.
	ListByUser(ctx context.Context, userID, after string, limit int) ([]domain.Booking, error)
	// Cancel ends a pending booking and releases its tickets, or returns
	// ErrNotPending.
	Cancel(ctx context.Context, id, userID string) (domain.Booking, error)
	// ExpireNext ends one booking that was not paid in time and releases its
	// tickets. It leaves out the IDs in skip. The ID is empty when there is
	// none left, and is also set when ending that booking failed.
	ExpireNext(ctx context.Context, skip []string) (id string, err error)
	// Confirm issues the tickets when p pays for a pending booking. In every
	// other case, except for a repetition, it asks for a refund.
	Confirm(ctx context.Context, p domain.Payment) (domain.Decision, error)
	Availability(ctx context.Context, eventID string) ([]domain.Availability, error)
	// Mismatches returns the ticket types whose stock does not equal the sum of
	// their bookings.
	Mismatches(ctx context.Context) ([]string, error)
}

// Bookings implements the use cases of the service.
type Bookings struct {
	repo Repository
	hold time.Duration
	log  *slog.Logger
}

// New returns the use cases. Tickets are held for the duration hold.
func New(repo Repository, hold time.Duration, log *slog.Logger) *Bookings {
	return &Bookings{repo, hold, log}
}

// Create books tickets. Repeating a request with the same key returns the
// booking of the first one, whatever became of it.
func (s *Bookings) Create(ctx context.Context, userID, eventID, key string, wishes []domain.Wish) (domain.Booking, error) {
	order, problems := domain.NewOrder(userID, eventID, key, wishes)
	if len(problems) > 0 {
		return domain.Booking{}, invalid(problems)
	}
	if b, err := s.previous(ctx, order); !errors.Is(err, domain.ErrNotFound) {
		return b, err
	}

	b, err := s.repo.Create(ctx, order, s.hold)
	if err == nil {
		s.log.InfoContext(ctx, "booking created", "booking_id", b.ID, "user_id", userID, "event_id", b.EventID)
		return b, nil
	}
	code := apperror.Internal
	switch {
	case errors.Is(err, domain.ErrUnavailable):
		code = apperror.TicketsUnavailable
	case errors.Is(err, domain.ErrPendingExists):
		code = apperror.PendingBookingExists
	case !errors.Is(err, domain.ErrKeyUsed):
		return domain.Booking{}, err
	}
	// The same request may have succeeded in the meantime. It then holds the
	// last ticket, or is the unpaid booking that is in the way.
	if b, previousErr := s.previous(ctx, order); !errors.Is(previousErr, domain.ErrNotFound) {
		return b, previousErr
	}
	return domain.Booking{}, apperror.Wrap(code, err)
}

func (s *Bookings) previous(ctx context.Context, order domain.Order) (domain.Booking, error) {
	b, err := s.repo.ByKey(ctx, order.UserID, order.IdempotencyKey)
	if err != nil {
		return domain.Booking{}, err
	}
	if !bytes.Equal(b.RequestHash, order.Hash()) {
		return domain.Booking{}, apperror.New(apperror.IdempotencyKeyReused)
	}
	return b, nil
}

// Get returns a booking of the user.
func (s *Bookings) Get(ctx context.Context, id, userID string) (domain.Booking, error) {
	b, err := s.repo.ByID(ctx, id, userID)
	return b, toAppError(err, apperror.Internal)
}

// Payable returns a booking that the user can still pay for.
func (s *Bookings) Payable(ctx context.Context, id, userID string) (domain.Booking, error) {
	b, err := s.repo.ByID(ctx, id, userID)
	if err != nil {
		return domain.Booking{}, toAppError(err, apperror.Internal)
	}
	if b.Status != domain.Pending || !time.Now().Before(b.ExpiresAt) {
		return domain.Booking{}, apperror.New(apperror.BookingNotPayable)
	}
	return b, nil
}

// List returns one page of the bookings of a user. The cursor of the next page
// is empty on the last one.
func (s *Bookings) List(ctx context.Context, userID string, limit int32, cursor string) (bookings []domain.Booking, next string, err error) {
	size, after, problems := domain.Page(limit, cursor)
	if len(problems) > 0 {
		return nil, "", invalid(problems)
	}
	bookings, err = s.repo.ListByUser(ctx, userID, after, size+1)
	if err != nil {
		return nil, "", err
	}
	if len(bookings) > size {
		bookings = bookings[:size]
		next = bookings[size-1].ID
	}
	return bookings, next, nil
}

// Cancel ends a booking that is not paid yet.
func (s *Bookings) Cancel(ctx context.Context, id, userID string) (domain.Booking, error) {
	b, err := s.repo.Cancel(ctx, id, userID)
	if err != nil {
		return domain.Booking{}, toAppError(err, apperror.BookingNotCancellable)
	}
	s.log.InfoContext(ctx, "booking cancelled", "booking_id", id, "user_id", userID)
	return b, nil
}

// Confirm handles a received payment. It is safe to repeat.
func (s *Bookings) Confirm(ctx context.Context, p domain.Payment) error {
	decision, err := s.repo.Confirm(ctx, p)
	if err != nil {
		return err
	}
	log := s.log.With("booking_id", p.BookingID, "payment_id", p.ID)
	switch decision {
	case domain.PaymentAccepted:
		log.InfoContext(ctx, "booking confirmed")
	case domain.PaymentRejected:
		log.WarnContext(ctx, "payment rejected, the money will be refunded")
	}
	return nil
}

// Availability returns the remaining tickets of an event. An event that was just
// published can be unknown for a moment.
func (s *Bookings) Availability(ctx context.Context, eventID string) ([]domain.Availability, error) {
	items, err := s.repo.Availability(ctx, eventID)
	if err == nil && len(items) == 0 {
		err = domain.ErrNotFound
	}
	return items, toAppError(err, apperror.Internal)
}

// ExpireDue ends all bookings that were not paid in time. One that cannot be
// ended does not keep the others from releasing their tickets.
func (s *Bookings) ExpireDue(ctx context.Context) error {
	var failed []string
	var errs []error
	count := 0
	for ctx.Err() == nil {
		id, err := s.repo.ExpireNext(ctx, failed)
		if err != nil {
			errs = append(errs, fmt.Errorf("expire booking %q: %w", id, err))
			if id == "" {
				break
			}
			failed = append(failed, id)
			continue
		}
		if id == "" {
			break
		}
		count++
	}
	if count > 0 {
		s.log.InfoContext(ctx, "bookings expired", "count", count)
	}
	return errors.Join(errs...)
}

// CheckStock fails when the stock does not equal the sum of the bookings, which
// can only be the result of a bug or a manual change.
func (s *Bookings) CheckStock(ctx context.Context) error {
	ids, err := s.repo.Mismatches(ctx)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		return fmt.Errorf("stock differs from the bookings for ticket types %v", ids)
	}
	return nil
}

func toAppError(err error, notPending apperror.Code) error {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return apperror.New(apperror.NotFound)
	case errors.Is(err, domain.ErrNotPending):
		return apperror.New(notPending)
	}
	return err
}

func invalid(problems []domain.Problem) error {
	fields := make([]apperror.Field, len(problems))
	for i, p := range problems {
		fields[i] = apperror.Field{Name: p.Field, Reason: p.Rule}
	}
	return apperror.Invalid(fields...)
}
