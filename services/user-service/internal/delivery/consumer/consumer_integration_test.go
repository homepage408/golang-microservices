//go:build integration

package consumer_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/pkg/testkit"
	"github.com/homepage408/golang-microservices/services/user-service/internal/delivery/consumer"
	"github.com/homepage408/golang-microservices/services/user-service/internal/repository"
)

type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(40 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// TestConsumer uses one broker and one database for all scenarios, which build
// on each other.
func TestConsumer(t *testing.T) {
	t.Parallel()
	kafka := testkit.NewKafka(t)
	pg := testkit.StartPostgres(t)
	kafka.Start(t)
	pg.Migrate(t, "user")
	db := pg.Open(t, "user")

	group := events.Group("user-service", events.UserRegistered)
	other := events.Group("other-service", events.UserRegistered)
	kafka.CreateTopics(t, events.UserRegistered,
		events.RetryTopic(group), events.DeadLetterTopic(group), events.RetryTopic(other), events.DeadLetterTopic(other))
	producer, queues, out := kafka.Producer(t), kafkax.NewDeadLetters(kafka.Client(t)), &logs{}

	start := func(t *testing.T, service string, handler kafkax.Handler) (stop func()) {
		t.Helper()
		c, err := kafkax.NewConsumer(kafka.Config, kafkax.ConsumerOptions{
			Service: service, Topic: events.UserRegistered, Handler: handler, DeadLetters: producer,
			Log: slog.New(slog.NewJSONHandler(out, nil)), RetryMin: 50 * time.Millisecond, RetryMax: 200 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- c.Run(ctx) }()
		return sync.OnceFunc(func() {
			cancel()
			if err := errors.Join(<-done, c.Close()); err != nil {
				t.Errorf("stop consumer: %v", err)
			}
		})
	}
	send := func(t *testing.T, topic string, value []byte) {
		t.Helper()
		// One key, so that all messages are in the same partition.
		if err := errors.Join(producer.Publish(t.Context(), kafkax.Message{Topic: topic, Key: "k", Value: value})...); err != nil {
			t.Fatal(err)
		}
	}
	event := func(t *testing.T, userID string) []byte {
		t.Helper()
		raw, err := protojson.Marshal(&eventsv1.UserRegistered{
			EventId: uuid.NewString(), OccurredAt: timestamppb.Now(), UserId: userID, Email: "budi@example.com", FullName: "Budi",
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	profiles := func(t *testing.T, userID string) (n int) {
		t.Helper()
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM user_profiles WHERE user_id = $1`, userID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	dead := func(t *testing.T) int64 {
		t.Helper()
		n, err := queues.Count(group)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	handler := consumer.UserRegistered(repository.NewProfiles(db))
	stop := start(t, "user-service", handler)
	defer func() { stop() }()

	t.Run("the same event twice makes one profile", func(t *testing.T) {
		id, last := uuid.NewString(), uuid.NewString()
		payload := event(t, id)
		send(t, events.UserRegistered, payload)
		send(t, events.UserRegistered, payload)
		send(t, events.UserRegistered, event(t, last))
		eventually(t, "last event handled", func() bool { return profiles(t, last) == 1 })
		if n := profiles(t, id); n != 1 || dead(t) != 0 {
			t.Errorf("%d profiles, %d dead letters", n, dead(t))
		}
	})

	t.Run("a broken payload does not block the next message", func(t *testing.T) {
		id := uuid.NewString()
		send(t, events.UserRegistered, []byte(`{"email": rahasia@example.com`))
		send(t, events.UserRegistered, event(t, id))
		eventually(t, "next event handled", func() bool { return profiles(t, id) == 1 })
		var got []kafkax.Message
		if err := queues.List(t.Context(), group, func(m kafkax.Message) error { got = append(got, m); return nil }); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Headers[kafkax.HeaderReason] != "payload is not a valid UserRegistered" ||
			got[0].Headers[kafkax.HeaderOriginTopic] != events.UserRegistered || got[0].Headers[kafkax.HeaderOriginOffset] == "" {
			t.Errorf("dead letters = %+v", got)
		}
	})

	t.Run("a database outage holds messages", func(t *testing.T) {
		before, id := dead(t), uuid.NewString()
		pg.Stop(t)
		seen := strings.Count(out.String(), `"unavailable":true`)
		send(t, events.UserRegistered, event(t, id))
		// More failures than the limit for other errors.
		eventually(t, "several tries", func() bool { return strings.Count(out.String(), `"unavailable":true`) > seen+6 })
		pg.Start(t)
		eventually(t, "handled after the outage", func() bool {
			var n int
			err := db.QueryRow(t.Context(), `SELECT count(*) FROM user_profiles WHERE user_id = $1`, id).Scan(&n)
			return err == nil && n == 1
		})
		if after := dead(t); after != before {
			t.Errorf("%d messages were given up during the outage", after-before)
		}
	})

	t.Run("a replay only reaches the group that failed", func(t *testing.T) {
		// Both groups fail once, then their bugs are fixed.
		stop()
		var mu sync.Mutex
		var fixed bool
		handled := map[string]int{}
		record := func(service string) kafkax.Handler {
			return func(_ context.Context, m kafkax.Message) error {
				mu.Lock()
				defer mu.Unlock()
				if string(m.Value) != "replay-me" {
					return nil
				}
				if !fixed {
					return kafkax.Permanent("bug in " + service)
				}
				handled[service+" from "+m.Topic]++
				return nil
			}
		}
		total := func() (n int) {
			mu.Lock()
			defer mu.Unlock()
			for _, c := range handled {
				n += c
			}
			return n
		}
		stopUser, stopOther := start(t, "user-service", record("user")), start(t, "other-service", record("other"))
		defer stopUser()
		defer stopOther()
		before := dead(t)
		send(t, events.UserRegistered, []byte("replay-me"))
		eventually(t, "both gave up", func() bool {
			n, err := queues.Count(other)
			return err == nil && n == 1 && dead(t) == before+1
		})
		mu.Lock()
		fixed = true
		mu.Unlock()

		n, err := queues.Replay(t.Context(), group, producer)
		if err != nil || int64(n) != before+1 {
			t.Fatalf("Replay() = %d, %v, want %d", n, err, before+1)
		}
		eventually(t, "handled again", func() bool { return total() == 1 })
		time.Sleep(500 * time.Millisecond) // time for a wrong delivery to show up
		mu.Lock()
		if want := map[string]int{"user from " + events.RetryTopic(group): 1}; fmt.Sprint(handled) != fmt.Sprint(want) {
			t.Errorf("handled = %v, want %v", handled, want)
		}
		mu.Unlock()
		if dead(t) != 0 {
			t.Error("replayed messages are still in the queue")
		}
		if n, err := queues.Replay(t.Context(), group, producer); n != 0 || err != nil {
			t.Errorf("second Replay() = %d, %v", n, err)
		}
	})

	t.Run("shutdown commits the message in progress", func(t *testing.T) {
		var mu sync.Mutex
		var values []string
		running := make(chan struct{})
		slow := func(ctx context.Context, m kafkax.Message) error {
			if string(m.Value) == "slow" {
				close(running)
				time.Sleep(300 * time.Millisecond)
			}
			mu.Lock()
			defer mu.Unlock()
			values = append(values, string(m.Value))
			return ctx.Err()
		}
		stopSlow := start(t, "user-service", slow)
		send(t, events.UserRegistered, []byte("slow"))
		<-running
		stopSlow()
		send(t, events.UserRegistered, []byte("last"))
		stop = start(t, "user-service", slow)
		eventually(t, "message after the restart", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(values) > 0 && values[len(values)-1] == "last"
		})
		mu.Lock()
		defer mu.Unlock()
		if n := strings.Count(strings.Join(values, " "), "slow"); n != 1 {
			t.Errorf("the message was handled %d times: %v", n, values)
		}
	})

	if s := out.String(); strings.Contains(s, "@example.com") {
		t.Error("the logs contain email addresses")
	}
}
