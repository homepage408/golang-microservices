// Package outbox stores events in the same transaction as the change they
// describe, so that neither can exist without the other.
package outbox

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/homepage408/golang-microservices/pkg/requestid"
)

// Event is a message for Kafka.
type Event struct {
	// ID is the event_id inside Payload. Consumers use it to skip duplicates.
	ID      string
	Topic   string
	Key     string
	Payload proto.Message
}

// Write adds an event to the outbox table. It takes a transaction on purpose.
func Write(ctx context.Context, tx pgx.Tx, e Event) error {
	payload, err := protojson.Marshal(e.Payload)
	if err != nil {
		return fmt.Errorf("encode %s: %w", e.Topic, err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO outbox_events (id, topic, message_key, payload, request_id)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''))`,
		e.ID, e.Topic, e.Key, payload, requestid.FromContext(ctx))
	if err != nil {
		return fmt.Errorf("write %s to outbox: %w", e.Topic, err)
	}
	return nil
}
