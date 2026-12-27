// Package domain holds the entities and rules of event-service.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Errors of the rules below. Details of ErrInvalid and ErrNotPublishable are in
// a *RuleError.
var (
	ErrNotFound       = errors.New("not found")
	ErrNotEditable    = errors.New("event is already published")
	ErrInvalid        = errors.New("invalid input")
	ErrNotPublishable = errors.New("event cannot be published")
)

// RoleOrganizer may manage events.
const RoleOrganizer = "organizer"

// Currency is the only one supported. Amounts are whole rupiah.
const Currency = "IDR"

const (
	minTitle       = 3
	maxTitle       = 150
	maxDescription = 5000
	maxVenue       = 150
	maxCity        = 100
	maxTicketTypes = 10
	maxTypeName    = 50
	maxQuota       = 100_000
	maxPrice       = 1_000_000_000
)

// Problem names an invalid field and the rule it breaks.
type Problem struct{ Field, Rule string }

// RuleError lists everything that is wrong with an event.
type RuleError struct {
	Kind     error
	Problems []Problem
}

func (e *RuleError) Error() string { return fmt.Sprintf("%v: %v", e.Kind, e.Problems) }

// Unwrap returns ErrInvalid or ErrNotPublishable.
func (e *RuleError) Unwrap() error { return e.Kind }

func ruleError(kind error, problems []Problem) error {
	if len(problems) == 0 {
		return nil
	}
	return &RuleError{kind, problems}
}

// Status is the state of an event.
type Status string

// Known states. A published event never changes again.
const (
	Draft     Status = "draft"
	Published Status = "published"
)

// Details describe an event.
type Details struct {
	Title       string
	Description string
	Venue       string
	City        string
	StartsAt    time.Time
	EndsAt      time.Time
}

// TicketType is a category of tickets with its own price and quota.
type TicketType struct {
	ID           string
	Name         string
	PriceAmount  int64
	Currency     string
	Quota        int32
	SalesStartAt time.Time
	SalesEndAt   time.Time
}

// Event is a concert, seminar or similar.
type Event struct {
	ID          string
	OrganizerID string
	Status      Status
	Details
	TicketTypes []TicketType
}

// Change holds new values. Nil fields keep the current one.
type Change struct {
	Title, Description, Venue, City *string
	StartsAt, EndsAt                *time.Time
}

// NewEvent returns a draft without tickets.
func NewEvent(organizerID string, d Details) (Event, error) {
	d, problems := normalize(d)
	return Event{OrganizerID: organizerID, Status: Draft, Details: d}, ruleError(ErrInvalid, problems)
}

// Apply changes the details of a draft.
func (e *Event) Apply(c Change) error {
	if e.Status != Draft {
		return ErrNotEditable
	}
	d := e.Details
	set(&d.Title, c.Title)
	set(&d.Description, c.Description)
	set(&d.Venue, c.Venue)
	set(&d.City, c.City)
	set(&d.StartsAt, c.StartsAt)
	set(&d.EndsAt, c.EndsAt)
	d, problems := normalize(d)
	if len(problems) > 0 {
		return ruleError(ErrInvalid, problems)
	}
	e.Details = d
	return nil
}

func set[T any](field, value *T) {
	if value != nil {
		*field = *value
	}
}

// SetTicketTypes replaces all ticket types of a draft.
func (e *Event) SetTicketTypes(types []TicketType) error {
	if e.Status != Draft {
		return ErrNotEditable
	}
	var problems []Problem
	if len(types) > maxTicketTypes {
		return ruleError(ErrInvalid, []Problem{{"ticket_types", "max"}})
	}
	checked, names := make([]TicketType, len(types)), map[string]bool{}
	for i, t := range types {
		field := func(name string) string { return fmt.Sprintf("ticket_types[%d].%s", i, name) }
		t.Name = strings.TrimSpace(t.Name)
		t.Currency = Currency
		t.SalesStartAt, t.SalesEndAt = wholeSeconds(t.SalesStartAt), wholeSeconds(t.SalesEndAt)

		problems = append(problems, checkText(field("name"), t.Name, 1, maxTypeName)...)
		if key := strings.ToLower(t.Name); names[key] {
			problems = append(problems, Problem{field("name"), "duplicate"})
		} else {
			names[key] = true
		}
		problems = append(problems, checkRange(field("price_amount"), t.PriceAmount, maxPrice)...)
		problems = append(problems, checkRange(field("quota"), int64(t.Quota), maxQuota)...)
		problems = append(problems, checkPeriod(field("sales_start_at"), t.SalesStartAt, field("sales_end_at"), t.SalesEndAt)...)
		checked[i] = t
	}
	if len(problems) > 0 {
		return ruleError(ErrInvalid, problems)
	}
	e.TicketTypes = checked
	return nil
}

// Publish makes a draft visible to everybody. After this, booking-service has a
// copy of prices and quotas, so they cannot change any more.
func (e *Event) Publish(now time.Time) error {
	if e.Status != Draft {
		return ErrNotEditable
	}
	var problems []Problem
	if !e.StartsAt.After(now) {
		problems = append(problems, Problem{"starts_at", "must_be_in_the_future"})
	}
	if len(e.TicketTypes) == 0 {
		problems = append(problems, Problem{"ticket_types", "required"})
	}
	for i, t := range e.TicketTypes {
		field := fmt.Sprintf("ticket_types[%d].sales_end_at", i)
		if t.SalesEndAt.After(e.StartsAt) {
			problems = append(problems, Problem{field, "must_not_be_after_starts_at"})
		}
		if !t.SalesEndAt.After(now) {
			problems = append(problems, Problem{field, "must_be_in_the_future"})
		}
	}
	if len(problems) > 0 {
		return ruleError(ErrNotPublishable, problems)
	}
	e.Status = Published
	return nil
}

func normalize(d Details) (Details, []Problem) {
	d.Title, d.Venue, d.City = strings.TrimSpace(d.Title), strings.TrimSpace(d.Venue), strings.TrimSpace(d.City)
	d.Description = strings.TrimSpace(d.Description)
	d.StartsAt, d.EndsAt = wholeSeconds(d.StartsAt), wholeSeconds(d.EndsAt)

	problems := checkText("title", d.Title, minTitle, maxTitle)
	if utf8.RuneCountInString(d.Description) > maxDescription {
		problems = append(problems, Problem{"description", "max"})
	}
	if strings.ContainsFunc(d.Description, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) {
		problems = append(problems, Problem{"description", "control_characters"})
	}
	problems = append(problems, checkText("venue", d.Venue, 1, maxVenue)...)
	problems = append(problems, checkText("city", d.City, 1, maxCity)...)
	problems = append(problems, checkPeriod("starts_at", d.StartsAt, "ends_at", d.EndsAt)...)
	return d, problems
}

// wholeSeconds keeps what the API returns equal to what is stored.
func wholeSeconds(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

func checkText(field, value string, shortest, longest int) []Problem {
	switch n := utf8.RuneCountInString(value); {
	case n == 0:
		return []Problem{{field, "required"}}
	case n < shortest:
		return []Problem{{field, "min"}}
	case n > longest:
		return []Problem{{field, "max"}}
	case strings.ContainsFunc(value, unicode.IsControl):
		return []Problem{{field, "control_characters"}}
	}
	return nil
}

func checkRange(field string, value, highest int64) []Problem {
	switch {
	case value < 1:
		return []Problem{{field, "min"}}
	case value > highest:
		return []Problem{{field, "max"}}
	}
	return nil
}

func checkPeriod(startField string, start time.Time, endField string, end time.Time) []Problem {
	var problems []Problem
	if start.IsZero() {
		problems = append(problems, Problem{startField, "required"})
	}
	if end.IsZero() {
		problems = append(problems, Problem{endField, "required"})
	}
	if len(problems) == 0 && !end.After(start) {
		problems = append(problems, Problem{endField, "must_be_after_" + startField[strings.LastIndex(startField, ".")+1:]})
	}
	return problems
}
