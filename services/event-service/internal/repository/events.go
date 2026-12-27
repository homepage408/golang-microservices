// Package repository stores the data of event-service.
package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/services/event-service/internal/domain"
)

// Events implements usecase.Repository.
type Events struct{ db *pgxpool.Pool }

// NewEvents returns a repository that uses db.
func NewEvents(db *pgxpool.Pool) *Events { return &Events{db} }

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// scanEvent reads the columns id, organizer_id, status, title, description,
// venue, city, starts_at and ends_at.
func scanEvent(row pgx.CollectableRow) (domain.Event, error) {
	var e domain.Event
	err := row.Scan(&e.ID, &e.OrganizerID, &e.Status, &e.Title, &e.Description, &e.Venue, &e.City, &e.StartsAt, &e.EndsAt)
	e.StartsAt, e.EndsAt = e.StartsAt.UTC(), e.EndsAt.UTC()
	return e, err
}

// load runs a query for events and adds their ticket types.
func load(ctx context.Context, q querier, sql string, args ...any) ([]domain.Event, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	found, err := pgx.CollectRows(rows, scanEvent)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	if len(found) == 0 {
		return nil, nil
	}

	ids, byID := make([]string, len(found)), make(map[string]*domain.Event, len(found))
	for i := range found {
		ids[i] = found[i].ID
		byID[found[i].ID] = &found[i]
	}
	rows, err = q.Query(ctx, `
		SELECT event_id, id, name, price_amount, currency, quota, sales_start_at, sales_end_at
		  FROM ticket_types WHERE event_id = ANY($1::uuid[]) ORDER BY id`, ids)
	if err != nil {
		return nil, fmt.Errorf("query ticket types: %w", err)
	}
	var eventID string
	var t domain.TicketType
	_, err = pgx.ForEachRow(rows, []any{&eventID, &t.ID, &t.Name, &t.PriceAmount, &t.Currency, &t.Quota, &t.SalesStartAt, &t.SalesEndAt}, func() error {
		t.SalesStartAt, t.SalesEndAt = t.SalesStartAt.UTC(), t.SalesEndAt.UTC()
		e := byID[eventID]
		e.TicketTypes = append(e.TicketTypes, t)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("query ticket types: %w", err)
	}
	return found, nil
}

func single(found []domain.Event, err error) (domain.Event, error) {
	if err != nil {
		return domain.Event{}, err
	}
	if len(found) == 0 {
		return domain.Event{}, domain.ErrNotFound
	}
	return found[0], nil
}

// Published implements usecase.Repository.
func (r *Events) Published(ctx context.Context, id string) (domain.Event, error) {
	return single(load(ctx, r.db, `
		SELECT id, organizer_id, status, title, description, venue, city, starts_at, ends_at
		  FROM events WHERE id = $1 AND status = 'published'`, id))
}

// List implements usecase.Repository.
func (r *Events) List(ctx context.Context, f domain.Filter, after *domain.Cursor, limit int) ([]domain.Event, error) {
	var from, afterStart *time.Time
	var afterID *string
	if !f.From.IsZero() {
		from = &f.From
	}
	if after != nil {
		afterStart, afterID = &after.StartsAt, &after.ID
	}
	return load(ctx, r.db, `
		SELECT id, organizer_id, status, title, '' AS description, venue, city, starts_at, ends_at
		  FROM events
		 WHERE status = 'published' AND ends_at > now()
		   AND ($1 = '' OR search @@ websearch_to_tsquery('simple', $1))
		   AND ($2 = '' OR lower(city) = lower($2))
		   AND ($3::timestamptz IS NULL OR starts_at >= $3)
		   AND ($4::timestamptz IS NULL OR (starts_at, id) > ($4, $5::uuid))
		 ORDER BY starts_at, id LIMIT $6`,
		f.Query, f.City, from, afterStart, afterID, limit)
}

// ListByOrganizer implements usecase.Repository. IDs grow with time, so the ID
// alone is the position.
func (r *Events) ListByOrganizer(ctx context.Context, organizerID string, after *domain.Cursor, limit int) ([]domain.Event, error) {
	var afterID *string
	if after != nil {
		afterID = &after.ID
	}
	return load(ctx, r.db, `
		SELECT id, organizer_id, status, title, description, venue, city, starts_at, ends_at
		  FROM events
		 WHERE organizer_id = $1 AND ($2::uuid IS NULL OR id < $2)
		 ORDER BY id DESC LIMIT $3`, organizerID, afterID, limit)
}

// Create implements usecase.Repository.
func (r *Events) Create(ctx context.Context, e domain.Event) (domain.Event, error) {
	return single(load(ctx, r.db, `
		INSERT INTO events (organizer_id, title, description, venue, city, starts_at, ends_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, organizer_id, status, title, description, venue, city, starts_at, ends_at`,
		e.OrganizerID, e.Title, e.Description, e.Venue, e.City, e.StartsAt, e.EndsAt))
}

// Edit implements usecase.Repository. The lock makes changes of the same event
// wait for each other, so that a message never differs from the database.
func (r *Events) Edit(ctx context.Context, id, organizerID string, change func(*domain.Event, time.Time) error) (domain.Event, error) {
	var e domain.Event
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var err error
		e, err = single(load(ctx, tx, `
			SELECT id, organizer_id, status, title, description, venue, city, starts_at, ends_at
			  FROM events WHERE id = $1 AND organizer_id = $2 FOR UPDATE`, id, organizerID))
		if err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
			return fmt.Errorf("read time: %w", err)
		}
		before := e
		if err := change(&e, now); err != nil {
			return err
		}

		publish := before.Status == domain.Draft && e.Status == domain.Published
		if _, err := tx.Exec(ctx, `
			UPDATE events SET title = $2, description = $3, venue = $4, city = $5, starts_at = $6, ends_at = $7,
			       status = $8, published_at = CASE WHEN $9 THEN $10::timestamptz ELSE published_at END, updated_at = now()
			 WHERE id = $1`,
			e.ID, e.Title, e.Description, e.Venue, e.City, e.StartsAt, e.EndsAt, e.Status, publish, now); err != nil {
			return fmt.Errorf("update event: %w", err)
		}
		if !slices.Equal(before.TicketTypes, e.TicketTypes) {
			if err := replaceTicketTypes(ctx, tx, &e); err != nil {
				return err
			}
		}
		if publish {
			return writePublished(ctx, tx, e, now)
		}
		return nil
	})
	if err != nil {
		return domain.Event{}, err
	}
	return e, nil
}

func replaceTicketTypes(ctx context.Context, tx pgx.Tx, e *domain.Event) error {
	if _, err := tx.Exec(ctx, `DELETE FROM ticket_types WHERE event_id = $1`, e.ID); err != nil {
		return fmt.Errorf("remove ticket types: %w", err)
	}
	for i := range e.TicketTypes {
		t := &e.TicketTypes[i]
		// IDs from one process always grow, which keeps the order of the list.
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		t.ID = id.String()
		if _, err := tx.Exec(ctx, `
			INSERT INTO ticket_types (id, event_id, name, price_amount, currency, quota, sales_start_at, sales_end_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			t.ID, e.ID, t.Name, t.PriceAmount, t.Currency, t.Quota, t.SalesStartAt, t.SalesEndAt); err != nil {
			return fmt.Errorf("add ticket type: %w", err)
		}
	}
	return nil
}

func writePublished(ctx context.Context, tx pgx.Tx, e domain.Event, now time.Time) error {
	if len(e.TicketTypes) == 0 {
		return errors.New("refusing to announce an event without tickets")
	}
	messageID, err := uuid.NewV7()
	if err != nil {
		return err
	}
	payload := &eventsv1.EventPublished{
		EventId: messageID.String(), OccurredAt: timestamppb.New(now), SubjectEventId: e.ID, Title: e.Title,
	}
	for _, t := range e.TicketTypes {
		payload.TicketTypes = append(payload.TicketTypes, &eventsv1.EventPublished_TicketType{
			TicketTypeId: t.ID, Name: t.Name, PriceAmount: t.PriceAmount, Currency: t.Currency, Quota: t.Quota,
			SalesStartAt: timestamppb.New(t.SalesStartAt), SalesEndAt: timestamppb.New(t.SalesEndAt),
		})
	}
	return outbox.Write(ctx, tx, outbox.Event{
		ID: messageID.String(), Topic: events.EventPublished, Key: e.ID, Payload: payload,
	})
}
