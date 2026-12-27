package outbox

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/pkg/backoff"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
)

// DefaultPublishTimeout limits how long a batch waits for Kafka.
const DefaultPublishTimeout = 10 * time.Second

const (
	eventVersion   = "1"
	maxErrorLength = 500
	retention      = 7 * 24 * time.Hour
	databaseTime   = 5 * time.Second
)

// RelayOptions configures a Relay. Zero values select the defaults.
type RelayOptions struct {
	BatchSize int
	// PollInterval is the pause when there is nothing to send.
	PollInterval time.Duration
	// Lease is how long claimed events are hidden from other relays, and the
	// longest pause until a failed event is sent again.
	Lease time.Duration
	// PublishTimeout must be shorter than Lease, or another relay sends the
	// same events at the same time.
	PublishTimeout time.Duration
}

// Relay publishes the events of the outbox table at least once. Several relays
// can work on the same table. Events with the same key are normally sent in
// order, but a retry can arrive after a newer event.
type Relay struct {
	db        *pgxpool.Pool
	publisher kafkax.Publisher
	log       *slog.Logger
	opts      RelayOptions
}

// NewRelay returns a relay for the outbox table in db.
func NewRelay(db *pgxpool.Pool, publisher kafkax.Publisher, log *slog.Logger, opts RelayOptions) *Relay {
	if opts.BatchSize == 0 {
		opts.BatchSize = 100
	}
	if opts.PollInterval == 0 {
		opts.PollInterval = time.Second
	}
	if opts.Lease == 0 {
		opts.Lease = 30 * time.Second
	}
	if opts.PublishTimeout == 0 {
		opts.PublishTimeout = DefaultPublishTimeout
	}
	return &Relay{db, publisher, log, opts}
}

// Run publishes events until ctx is done. A batch in progress is finished
// first. It survives outages of the database and of Kafka.
func (r *Relay) Run(ctx context.Context) error {
	failures := 0
	for ctx.Err() == nil {
		claimed, failed, err := r.batch(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil || (failed > 0 && failed == claimed):
			// Nothing works, so claiming more events would not help.
			failures++
			if err != nil {
				r.log.Warn("outbox relay failed, trying again", "error", err)
			}
			backoff.Sleep(ctx, backoff.Delay(failures, r.opts.PollInterval, r.opts.Lease))
		case claimed == r.opts.BatchSize:
			failures = 0 // more events are waiting
		default:
			failures = 0
			backoff.Sleep(ctx, backoff.Delay(1, r.opts.PollInterval, r.opts.PollInterval))
		}
	}
	return nil
}

type claimedEvent struct {
	ID        string
	Topic     string
	Key       string
	Payload   []byte
	RequestID string
	Attempts  int
	CreatedAt time.Time
}

// batch claims, publishes and marks events. There is no open transaction while
// Kafka is busy.
func (r *Relay) batch(ctx context.Context) (claimed, failed int, err error) {
	events, err := r.claim(ctx)
	if err != nil || len(events) == 0 {
		return 0, 0, err
	}
	messages := make([]kafkax.Message, len(events))
	for i, e := range events {
		messages[i] = kafkax.Message{Topic: e.Topic, Key: e.Key, Value: e.Payload, Headers: map[string]string{
			kafkax.HeaderEventType: e.Topic, kafkax.HeaderEventVersion: eventVersion,
		}}
		if e.RequestID != "" {
			messages[i].Headers[kafkax.HeaderRequestID] = e.RequestID
		}
	}

	// From here on, a shutdown must not cause events to be sent twice.
	ctx = context.WithoutCancel(ctx)
	publishCtx, cancel := context.WithTimeout(ctx, r.opts.PublishTimeout)
	defer cancel()
	results := r.publisher.Publish(publishCtx, messages...)

	var sent, unsent, reasons []string
	for i, e := range events {
		if results[i] == nil {
			sent = append(sent, e.ID)
			continue
		}
		reason := results[i].Error()
		if len(reason) > maxErrorLength {
			reason = reason[:maxErrorLength]
		}
		unsent, reasons = append(unsent, e.ID), append(reasons, reason)
		r.log.Warn("event not published, trying again later",
			"event_id", e.ID, "topic", e.Topic, "request_id", e.RequestID,
			"attempts", e.Attempts, "waiting_since", e.CreatedAt, "error", reason)
	}
	if err := r.mark(ctx, sent, unsent, reasons); err != nil {
		return len(events), len(unsent), err
	}
	if len(sent) > 0 {
		r.log.Info("events published", "count", len(sent))
	}
	return len(events), len(unsent), nil
}

func (r *Relay) claim(ctx context.Context) ([]claimedEvent, error) {
	ctx, cancel := context.WithTimeout(ctx, databaseTime)
	defer cancel()
	rows, err := r.db.Query(ctx, `
		WITH claimed AS (
			UPDATE outbox_events
			   SET locked_until = now() + make_interval(secs => $1), attempts = attempts + 1
			 WHERE id IN (
			        SELECT id FROM outbox_events
			         WHERE published_at IS NULL AND (locked_until IS NULL OR locked_until < now())
			         ORDER BY created_at
			         LIMIT $2
			         FOR UPDATE SKIP LOCKED)
			RETURNING id, topic, message_key, payload, COALESCE(request_id, '') AS request_id, attempts, created_at)
		SELECT * FROM claimed ORDER BY created_at, id`,
		r.opts.Lease.Seconds(), r.opts.BatchSize)
	if err != nil {
		return nil, fmt.Errorf("claim events: %w", err)
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[claimedEvent])
	if err != nil {
		return nil, fmt.Errorf("claim events: %w", err)
	}
	return events, nil
}

func (r *Relay) mark(ctx context.Context, sent, unsent, reasons []string) error {
	ctx, cancel := context.WithTimeout(ctx, databaseTime)
	defer cancel()
	_, err := r.db.Exec(ctx, `
		UPDATE outbox_events SET published_at = now(), locked_until = NULL, last_error = NULL
		 WHERE id = ANY($1::uuid[])`, sent)
	if err != nil {
		return fmt.Errorf("mark %d events as published: %w", len(sent), err)
	}
	if len(unsent) == 0 {
		return nil
	}
	_, err = r.db.Exec(ctx, `
		UPDATE outbox_events o SET last_error = f.reason,
		       locked_until = now() + make_interval(secs => LEAST(power(2, LEAST(o.attempts, 10)), $3::float8))
		  FROM unnest($1::uuid[], $2::text[]) AS f (id, reason)
		 WHERE o.id = f.id AND o.published_at IS NULL`, unsent, reasons, r.opts.Lease.Seconds())
	if err != nil {
		return fmt.Errorf("record %d failed events: %w", len(unsent), err)
	}
	return nil
}

// DeletePublished removes up to limit events that were published more than 7
// days ago and returns their number.
func DeletePublished(ctx context.Context, db *pgxpool.Pool, limit int) (int64, error) {
	tag, err := db.Exec(ctx, `
		DELETE FROM outbox_events WHERE id IN (
			SELECT id FROM outbox_events
			 WHERE published_at < now() - make_interval(secs => $1)
			 LIMIT $2)`, retention.Seconds(), limit)
	if err != nil {
		return 0, fmt.Errorf("delete published events: %w", err)
	}
	return tag.RowsAffected(), nil
}
