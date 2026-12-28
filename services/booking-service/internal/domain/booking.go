// Package domain holds the entities and rules of booking-service.
package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Errors returned by repositories.
var (
	ErrNotFound = errors.New("not found")
	// ErrUnavailable means sold out, not on sale, or not known yet.
	ErrUnavailable = errors.New("tickets are not available")
	// ErrPendingExists means that the user has an unpaid booking for the event.
	ErrPendingExists = errors.New("an unpaid booking exists")
	ErrKeyUsed       = errors.New("idempotency key is already used")
	ErrNotPending    = errors.New("booking is not waiting for a payment")
)

const (
	maxTickets   = 4
	minKey       = 16
	maxKey       = 100
	defaultLimit = 20
	maxLimit     = 50
)

// Status is the state of a booking.
type Status string

// Known states. A booking starts as pending and changes at most once.
const (
	Pending   Status = "pending_payment"
	Confirmed Status = "confirmed"
	Expired   Status = "expired"
	Cancelled Status = "cancelled"
)

// Booking holds tickets for a user.
type Booking struct {
	ID          string
	UserID      string
	EventID     string
	EventTitle  string
	Status      Status
	TotalAmount int64
	Currency    string
	ExpiresAt   time.Time
	RequestHash []byte
	Items       []Item
	// Tickets is only filled for a single booking, not in lists.
	Tickets []Ticket
}

// Item is one ticket type of a booking. The price is the one of the moment of
// booking.
type Item struct {
	TicketTypeID string
	Name         string
	Quantity     int32
	UnitPrice    int64
}

// Ticket is issued once the booking is paid. Whoever knows the code can use it.
type Ticket struct {
	ID           string
	TicketTypeID string
	Code         string
}

// Stock is what can be sold of one ticket type.
type Stock struct {
	TicketTypeID string
	Name         string
	PriceAmount  int64
	Currency     string
	Total        int32
	SalesStartAt time.Time
	SalesEndAt   time.Time
}

// Availability is the number of tickets nobody holds.
type Availability struct {
	TicketTypeID string
	Remaining    int32
}

// Payment is money that was received for a booking.
type Payment struct {
	ID        string
	BookingID string
	Amount    int64
	Currency  string
}

// Decision is what became of a payment.
type Decision int

// A payment that is not accepted has to be refunded.
const (
	// PaymentAccepted confirmed the booking.
	PaymentAccepted Decision = iota + 1
	// PaymentKnown was accepted before.
	PaymentKnown
	PaymentRejected
)

// NewTicketCode returns 128 random bits as text.
func NewTicketCode() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // never fails
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
}

// Problem names an invalid field and the rule it breaks.
type Problem struct{ Field, Rule string }

// Wish is the number of tickets of one type that a user asks for.
type Wish struct {
	TicketTypeID string
	Quantity     int32
}

// Order is a checked request for a booking. Its wishes are sorted, so that all
// transactions lock the stock in the same order.
type Order struct {
	UserID         string
	EventID        string
	IdempotencyKey string
	Wishes         []Wish
}

// NewOrder checks a request.
func NewOrder(userID, eventID, key string, wishes []Wish) (Order, []Problem) {
	var problems []Problem
	event, err := uuid.Parse(eventID)
	if err != nil {
		problems = append(problems, Problem{"event_id", "uuid"})
	}
	if len(key) < minKey || len(key) > maxKey || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		problems = append(problems, Problem{"Idempotency-Key", "16_to_100_visible_ascii_characters"})
	}
	switch {
	case len(wishes) == 0:
		problems = append(problems, Problem{"items", "required"})
	case len(wishes) > maxTickets:
		return Order{}, append(problems, Problem{"items", "max"})
	}

	sorted, seen, total := make([]Wish, len(wishes)), map[uuid.UUID]bool{}, int32(0)
	for i, w := range wishes {
		field := func(name string) string { return fmt.Sprintf("items[%d].%s", i, name) }
		id, err := uuid.Parse(w.TicketTypeID)
		switch {
		case err != nil:
			problems = append(problems, Problem{field("ticket_type_id"), "uuid"})
		case seen[id]:
			problems = append(problems, Problem{field("ticket_type_id"), "duplicate"})
		}
		seen[id] = true
		switch {
		case w.Quantity < 1:
			problems = append(problems, Problem{field("quantity"), "min"})
		case w.Quantity > maxTickets:
			problems = append(problems, Problem{field("quantity"), "max"})
		default:
			total += w.Quantity
		}
		sorted[i] = Wish{id.String(), w.Quantity}
	}
	if total > maxTickets {
		problems = append(problems, Problem{"items", "max_4_tickets"})
	}
	if len(problems) > 0 {
		return Order{}, problems
	}
	slices.SortFunc(sorted, func(a, b Wish) int { return strings.Compare(a.TicketTypeID, b.TicketTypeID) })
	return Order{userID, event.String(), key, sorted}, nil
}

// Hash identifies the content of the order. The order of its items does not
// matter.
func (o Order) Hash() []byte {
	var b strings.Builder
	b.WriteString(o.EventID)
	for _, w := range o.Wishes {
		fmt.Fprintf(&b, "|%s:%d", w.TicketTypeID, w.Quantity)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return sum[:]
}

// Page checks the parameters of a list. The cursor is the ID of the last
// booking on the previous page, or empty.
func Page(limit int32, cursor string) (size int, after string, problems []Problem) {
	switch {
	case limit == 0:
		limit = defaultLimit
	case limit < 0:
		problems = append(problems, Problem{"limit", "min"})
	case limit > maxLimit:
		problems = append(problems, Problem{"limit", "max"})
	}
	if cursor != "" {
		id, err := uuid.Parse(cursor)
		if err != nil {
			problems = append(problems, Problem{"cursor", "malformed"})
		}
		after = id.String()
	}
	return int(limit), after, problems
}
