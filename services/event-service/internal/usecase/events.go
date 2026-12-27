// Package usecase holds the business logic of event-service.
package usecase

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/services/event-service/internal/domain"
)

// Repository stores events. All methods return domain.ErrNotFound for events
// that do not exist or belong to somebody else.
type Repository interface {
	Create(ctx context.Context, e domain.Event) (domain.Event, error)
	// Edit locks an event of the organizer, calls change with the time of the
	// database, and stores the result. When change publishes the event, the
	// message for other services is stored in the same transaction.
	Edit(ctx context.Context, id, organizerID string, change func(e *domain.Event, now time.Time) error) (domain.Event, error)
	// Published never returns drafts.
	Published(ctx context.Context, id string) (domain.Event, error)
	// List returns up to limit published events that are not over, without
	// descriptions, ordered by start.
	List(ctx context.Context, f domain.Filter, after *domain.Cursor, limit int) ([]domain.Event, error)
	// ListByOrganizer returns up to limit events, the newest first.
	ListByOrganizer(ctx context.Context, organizerID string, after *domain.Cursor, limit int) ([]domain.Event, error)
}

// Cache holds published events. It never fails: without a cache, requests are
// only slower. Entries need no removal, because published events never change.
type Cache interface {
	Get(ctx context.Context, id string) (domain.Event, bool)
	Set(ctx context.Context, e domain.Event)
}

// Events implements the use cases of the service.
type Events struct {
	repo  Repository
	cache Cache
	log   *slog.Logger
}

// New returns the use cases.
func New(repo Repository, cache Cache, log *slog.Logger) *Events { return &Events{repo, cache, log} }

// Page is one page of a list. Next is empty on the last page.
type Page struct {
	Events []domain.Event
	Next   string
}

// Get returns a published event.
func (s *Events) Get(ctx context.Context, id string) (domain.Event, error) {
	if e, ok := s.cache.Get(ctx, id); ok {
		return e, nil
	}
	e, err := s.repo.Published(ctx, id)
	if err != nil {
		return domain.Event{}, toAppError(err)
	}
	s.cache.Set(ctx, e)
	return e, nil
}

// List searches published events.
func (s *Events) List(ctx context.Context, f domain.Filter, limit int32, cursor string) (Page, error) {
	return page(limit, cursor, f.Check(), func(after *domain.Cursor, n int) ([]domain.Event, error) {
		return s.repo.List(ctx, f, after, n)
	})
}

// ListMine returns the drafts and published events of an organizer.
func (s *Events) ListMine(ctx context.Context, organizerID string, limit int32, cursor string) (Page, error) {
	return page(limit, cursor, nil, func(after *domain.Cursor, n int) ([]domain.Event, error) {
		return s.repo.ListByOrganizer(ctx, organizerID, after, n)
	})
}

func page(limit int32, cursor string, problems []domain.Problem, load func(after *domain.Cursor, n int) ([]domain.Event, error)) (Page, error) {
	size, sizeProblems := domain.PageSize(limit)
	after, cursorProblems := domain.ParseCursor(cursor)
	if problems = slices.Concat(problems, sizeProblems, cursorProblems); len(problems) > 0 {
		return Page{}, withFields(apperror.ValidationFailed, problems)
	}
	// One more than needed shows whether there is another page.
	events, err := load(after, size+1)
	if err != nil {
		return Page{}, err
	}
	if len(events) <= size {
		return Page{Events: events}, nil
	}
	events = events[:size]
	last := events[size-1]
	return Page{events, domain.Cursor{StartsAt: last.StartsAt, ID: last.ID}.String()}, nil
}

// Create stores a new draft.
func (s *Events) Create(ctx context.Context, organizerID string, d domain.Details) (domain.Event, error) {
	e, err := domain.NewEvent(organizerID, d)
	if err == nil {
		e, err = s.repo.Create(ctx, e)
	}
	return e, toAppError(err)
}

// Update changes the details of a draft.
func (s *Events) Update(ctx context.Context, id, organizerID string, c domain.Change) (domain.Event, error) {
	e, err := s.repo.Edit(ctx, id, organizerID, func(e *domain.Event, _ time.Time) error { return e.Apply(c) })
	return e, toAppError(err)
}

// SetTicketTypes replaces the ticket types of a draft.
func (s *Events) SetTicketTypes(ctx context.Context, id, organizerID string, types []domain.TicketType) (domain.Event, error) {
	e, err := s.repo.Edit(ctx, id, organizerID, func(e *domain.Event, _ time.Time) error { return e.SetTicketTypes(types) })
	return e, toAppError(err)
}

// Publish makes a draft visible and tells the other services about it.
func (s *Events) Publish(ctx context.Context, id, organizerID string) (domain.Event, error) {
	e, err := s.repo.Edit(ctx, id, organizerID, func(e *domain.Event, now time.Time) error { return e.Publish(now) })
	if err != nil {
		return domain.Event{}, toAppError(err)
	}
	s.log.InfoContext(ctx, "event published", "event_id", id, "user_id", organizerID)
	return e, nil
}

func toAppError(err error) error {
	var rule *domain.RuleError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrNotFound):
		return apperror.New(apperror.NotFound)
	case errors.Is(err, domain.ErrNotEditable):
		return apperror.New(apperror.EventNotEditable)
	case errors.As(err, &rule) && errors.Is(err, domain.ErrNotPublishable):
		return withFields(apperror.EventNotPublishable, rule.Problems)
	case errors.As(err, &rule):
		return withFields(apperror.ValidationFailed, rule.Problems)
	default:
		return err
	}
}

func withFields(code apperror.Code, problems []domain.Problem) error {
	err := apperror.New(code)
	for _, p := range problems {
		err.Fields = append(err.Fields, apperror.Field{Name: p.Field, Reason: p.Rule})
	}
	return err
}
