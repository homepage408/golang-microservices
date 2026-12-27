//go:build integration

package outbox_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/pkg/requestid"
	"github.com/homepage408/golang-microservices/pkg/testkit"
)

// publisher records the messages it gets and then calls behave.
type publisher struct {
	mu       sync.Mutex
	messages []kafkax.Message
	behave   func(messages []kafkax.Message) []error
}

func (p *publisher) Publish(_ context.Context, messages ...kafkax.Message) []error {
	p.mu.Lock()
	p.messages = append(p.messages, messages...)
	behave := p.behave
	p.mu.Unlock()
	if behave != nil {
		return behave(messages)
	}
	return make([]error, len(messages))
}

func (p *publisher) keys() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	keys := make([]string, len(p.messages))
	for i, m := range p.messages {
		keys[i] = m.Key
	}
	return keys
}

func write(t *testing.T, db *pgxpool.Pool, key string) {
	t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	ctx := requestid.NewContext(t.Context(), "req-"+key)
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return outbox.Write(ctx, tx, outbox.Event{ID: id, Topic: "test", Key: key, Payload: &eventsv1.UserRegistered{EventId: id}})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, db *pgxpool.Pool, where string) (n int) {
	t.Helper()
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM outbox_events WHERE `+where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// run starts a relay and returns a function that stops it and waits.
func run(t *testing.T, db *pgxpool.Pool, p kafkax.Publisher, batch int) (stop func()) {
	t.Helper()
	relay := outbox.NewRelay(db, p, slog.New(slog.DiscardHandler), outbox.RelayOptions{
		BatchSize: batch, PollInterval: 20 * time.Millisecond, Lease: time.Second, PublishTimeout: 500 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }() // a relay that dies, see below
		if err := relay.Run(ctx); err != nil {
			t.Errorf("Run() = %v", err)
		}
	}()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func TestRelay(t *testing.T) {
	t.Parallel()
	pg := testkit.StartPostgres(t)
	pg.Migrate(t, "auth")
	db := pg.Open(t, "auth")
	// The subtests share the table, so they run one after the other.
	clear := func(t *testing.T) {
		t.Helper()
		if _, err := db.Exec(t.Context(), `DELETE FROM outbox_events`); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("sends events in order with headers", func(t *testing.T) {
		clear(t)
		for _, key := range []string{"a", "b", "c"} {
			write(t, db, key)
		}
		p := &publisher{}
		stop := run(t, db, p, 2)
		eventually(t, "all published", func() bool { return count(t, db, "published_at IS NOT NULL") == 3 })
		stop()
		if keys := p.keys(); !slices.Equal(keys, []string{"a", "b", "c"}) {
			t.Errorf("sent %v", keys)
		}
		h := p.messages[0].Headers
		if h[kafkax.HeaderEventType] != "test" || h[kafkax.HeaderEventVersion] != "1" || h[kafkax.HeaderRequestID] != "req-a" {
			t.Errorf("headers = %v", h)
		}
	})

	t.Run("a failed event is sent again, the others are not", func(t *testing.T) {
		clear(t)
		write(t, db, "good")
		write(t, db, "bad")
		var once sync.Once
		p := &publisher{behave: func(messages []kafkax.Message) []error {
			results := make([]error, len(messages))
			once.Do(func() {
				for i, m := range messages {
					if m.Key == "bad" {
						results[i] = errors.New("broker said no")
					}
				}
			})
			return results
		}}
		run(t, db, p, 10)
		eventually(t, "error recorded", func() bool { return count(t, db, "last_error = 'broker said no'") == 1 })
		eventually(t, "all published", func() bool { return count(t, db, "published_at IS NOT NULL AND last_error IS NULL") == 2 })
		if keys := p.keys(); !slices.Equal(keys, []string{"good", "bad", "bad"}) {
			t.Errorf("sent %v", keys)
		}
	})

	t.Run("a relay that dies after publishing does not lose events", func(t *testing.T) {
		clear(t)
		write(t, db, "x")
		died := make(chan struct{})
		run(t, db, &publisher{behave: func([]kafkax.Message) []error { close(died); panic("killed") }}, 10)
		<-died
		if n := count(t, db, "published_at IS NULL AND locked_until > now()"); n != 1 {
			t.Fatalf("%d events are leased, want 1", n)
		}
		p := &publisher{}
		run(t, db, p, 10)
		eventually(t, "sent by the next relay", func() bool { return count(t, db, "published_at IS NOT NULL") == 1 })
		if keys := p.keys(); len(keys) != 1 {
			t.Errorf("sent %v", keys)
		}
	})

	t.Run("two relays never claim the same event", func(t *testing.T) {
		clear(t)
		const total = 200
		for i := range total {
			write(t, db, string(rune('A'+i)))
		}
		slow := func(messages []kafkax.Message) []error {
			time.Sleep(5 * time.Millisecond)
			return make([]error, len(messages))
		}
		first, second := &publisher{behave: slow}, &publisher{behave: slow}
		run(t, db, first, 7)
		run(t, db, second, 7)
		eventually(t, "all published", func() bool { return count(t, db, "published_at IS NOT NULL") == total })
		a, b := first.keys(), second.keys()
		all := slices.Concat(a, b)
		slices.Sort(all)
		if len(a) == 0 || len(b) == 0 || len(all) != total || len(slices.Compact(all)) != total {
			t.Errorf("sent %d + %d events, %d expected without duplicates", len(a), len(b), total)
		}
	})

	t.Run("shutdown finishes the batch", func(t *testing.T) {
		clear(t)
		write(t, db, "x")
		publishing := make(chan struct{})
		stop := run(t, db, &publisher{behave: func([]kafkax.Message) []error {
			close(publishing)
			time.Sleep(100 * time.Millisecond)
			return []error{nil}
		}}, 10)
		<-publishing
		stop()
		if n := count(t, db, "published_at IS NOT NULL"); n != 1 {
			t.Error("the event was published but not marked")
		}
	})

	t.Run("only old published events are deleted", func(t *testing.T) {
		clear(t)
		for _, key := range []string{"old1", "old2", "recent", "waiting"} {
			write(t, db, key)
		}
		if _, err := db.Exec(t.Context(), `
			UPDATE outbox_events SET created_at = now() - interval '30 days',
			       published_at = CASE message_key WHEN 'waiting' THEN NULL WHEN 'recent' THEN now() - interval '6 days 23 hours'
			                      ELSE now() - interval '7 days 1 hour' END`); err != nil {
			t.Fatal(err)
		}
		for i, want := range []int64{1, 1, 0} {
			if n, err := outbox.DeletePublished(t.Context(), db, 1); err != nil || n != want {
				t.Fatalf("call %d: removed %d, %v", i, n, err)
			}
		}
		if n := count(t, db, "message_key IN ('recent', 'waiting')"); n != 2 {
			t.Errorf("%d events left, want 2", n)
		}
	})
}
