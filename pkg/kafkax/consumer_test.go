package kafkax

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/IBM/sarama"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
)

var errOutage = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}

func TestClassify(t *testing.T) {
	t.Parallel()
	_, refused := pgconn.Connect(t.Context(), "postgres://user@127.0.0.1:1/db?sslmode=disable")
	tests := []struct {
		name string
		err  error
		want errorKind
	}{
		{"permanent", fmt.Errorf("wrapped: %w", Permanent("bad")), kindPermanent},
		{"connection refused", refused, kindUnavailable},
		{"network error", errOutage, kindUnavailable},
		{"postgres shutting down", &pgconn.PgError{Code: "57P01"}, kindUnavailable},
		{"too many connections", &pgconn.PgError{Code: "53300"}, kindUnavailable},
		{"connection lost", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), kindUnavailable},
		{"timeout", fmt.Errorf("query: %w", context.DeadlineExceeded), kindUnavailable},
		{"gRPC unavailable", fmt.Errorf("call: %w", status.Error(codes.Unavailable, "")), kindUnavailable},
		{"service unavailable", apperror.New(apperror.ServiceUnavailable), kindUnavailable},
		{"deadlock", &pgconn.PgError{Code: "40P01"}, kindOther},
		{"constraint", &pgconn.PgError{Code: "23514"}, kindOther},
		{"gRPC internal", status.Error(codes.Internal, ""), kindOther},
		{"unknown", errors.New("x"), kindOther},
	}
	for _, tt := range tests {
		if got := classify(tt.err); got != tt.want {
			t.Errorf("%s: classify() = %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestReasonAndDecodeHidePersonalData(t *testing.T) {
	t.Parallel()
	const email = "budi@example.com"
	for _, err := range []error{
		errors.New("no user " + email),
		&pgconn.PgError{Code: "23505", Message: "duplicate " + email, Detail: email},
		Decode(Message{Value: []byte(`{"email": budi@example.com}`)}, &eventsv1.UserRegistered{}),
	} {
		if err == nil || strings.Contains(reason(err), email) || strings.Contains(reason(err), "budi") {
			t.Errorf("reason(%v) = %q", err, reason(err))
		}
	}
	if err := Decode(Message{Value: []byte(`{"added_later": 1, "email": "x"}`)}, &eventsv1.UserRegistered{}); err != nil {
		t.Errorf("unknown field: %v", err)
	}
}

type fakeDeadLetters struct {
	mu   sync.Mutex
	err  error
	sent []Message
}

func (f *fakeDeadLetters) Publish(_ context.Context, messages ...Message) []error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err == nil {
		f.sent = append(f.sent, messages...)
	}
	return []error{f.err}
}

type fakeSession struct {
	sarama.ConsumerGroupSession
	ctx       context.Context
	marked    []int64
	committed int
}

func (s *fakeSession) Context() context.Context { return s.ctx }
func (s *fakeSession) Commit()                  { s.committed = len(s.marked) }
func (s *fakeSession) MarkMessage(m *sarama.ConsumerMessage, _ string) {
	s.marked = append(s.marked, m.Offset)
}

type fakeClaim struct {
	sarama.ConsumerGroupClaim
	messages chan *sarama.ConsumerMessage
}

func (c fakeClaim) Messages() <-chan *sarama.ConsumerMessage { return c.messages }

func claimOf(topic string, n int) fakeClaim {
	c := fakeClaim{messages: make(chan *sarama.ConsumerMessage, n)}
	for i := range n {
		c.messages <- &sarama.ConsumerMessage{Topic: topic, Partition: 2, Offset: int64(i), Value: []byte("v")}
	}
	return c
}

func testConsumer(handler Handler, dead Publisher) *Consumer {
	return newConsumer(ConsumerOptions{
		Service: "svc", Topic: "topic", Handler: handler, DeadLetters: dead, Log: slog.New(slog.DiscardHandler),
		RetryMin: time.Millisecond, RetryMax: 2 * time.Millisecond, HandlerTimeout: time.Second,
	})
}

func TestConsumeClaim(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		fail  func(call int) error
		calls int
		dead  string // reason, or empty when the message must not be given up
	}{
		{"success", func(int) error { return nil }, 1, ""},
		{"permanent error", func(int) error { return Permanent("broken") }, 1, "broken"},
		{"other errors end after five tries", func(int) error { return &pgconn.PgError{Code: "40P01"} }, 5, "database error 40P01"},
		{"panic counts as a failure", func(int) error { panic("budi@example.com") }, 5, "handler panicked"},
		{"an outage does not use up tries", func(call int) error {
			if call <= 20 {
				return errOutage
			}
			return nil
		}, 21, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dead, session, calls := &fakeDeadLetters{}, &fakeSession{ctx: t.Context()}, 0
			c := testConsumer(func(_ context.Context, m Message) error {
				if m.Offset != 0 {
					return nil
				}
				calls++
				return tt.fail(calls)
			}, dead)
			claim := claimOf("topic", 2)
			close(claim.messages)
			if err := c.ConsumeClaim(session, claim); err != nil {
				t.Fatal(err)
			}
			if calls != tt.calls || session.committed != 2 {
				t.Errorf("%d calls, %d commits, want %d and 2", calls, session.committed, tt.calls)
			}
			if tt.dead == "" {
				if len(dead.sent) != 0 {
					t.Errorf("dead letters = %+v", dead.sent)
				}
				return
			}
			if len(dead.sent) != 1 {
				t.Fatalf("%d dead letters, want 1", len(dead.sent))
			}
			got := dead.sent[0]
			if got.Topic != "svc.topic.dlq" || string(got.Value) != "v" || got.Headers[HeaderReason] != tt.dead ||
				got.Headers[HeaderOriginTopic] != "topic" || got.Headers[HeaderOriginPartition] != "2" || got.Headers[HeaderOriginOffset] != "0" {
				t.Errorf("dead letter = %+v", got)
			}
		})
	}
}

func TestNoCommitWithoutDeadLetterQueue(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	session := &fakeSession{ctx: ctx}
	c := testConsumer(func(context.Context, Message) error { return Permanent("broken") }, &fakeDeadLetters{err: errors.New("kafka down")})
	if err := c.ConsumeClaim(session, claimOf("topic", 2)); err != nil {
		t.Fatal(err)
	}
	if len(session.marked) != 0 || session.committed != 0 {
		t.Errorf("marked %v, committed %d", session.marked, session.committed)
	}
}

func TestShutdown(t *testing.T) {
	t.Parallel()
	t.Run("a running handler finishes and is committed", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		session, calls := &fakeSession{ctx: ctx}, 0
		c := testConsumer(func(ctx context.Context, _ Message) error {
			calls++
			cancel()
			time.Sleep(10 * time.Millisecond)
			return ctx.Err()
		}, &fakeDeadLetters{})
		if err := c.ConsumeClaim(session, claimOf("topic", 3)); err != nil {
			t.Fatal(err)
		}
		if calls != 1 || session.committed != 1 {
			t.Errorf("%d calls, %d commits, want one of each", calls, session.committed)
		}
	})
	t.Run("a held message is released at once", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		session := &fakeSession{ctx: ctx}
		c := testConsumer(func(context.Context, Message) error {
			time.AfterFunc(10*time.Millisecond, cancel)
			return errOutage
		}, &fakeDeadLetters{})
		c.opts.RetryMin, c.opts.RetryMax = time.Hour, time.Hour
		if err := c.ConsumeClaim(session, claimOf("topic", 1)); err != nil {
			t.Fatal(err)
		}
		if session.committed != 0 {
			t.Error("an unhandled message was committed")
		}
	})
}

func TestOriginSurvivesReplay(t *testing.T) {
	t.Parallel()
	dead := &fakeDeadLetters{}
	c := testConsumer(nil, dead)
	m := Message{Topic: "svc.topic.retry", Offset: 9, Headers: map[string]string{
		HeaderOriginTopic: "topic", HeaderOriginPartition: "1", HeaderOriginOffset: "5", HeaderReason: "old",
	}}
	if !c.deadLetter(t.Context(), c.log, m, "new") {
		t.Fatal("not stored")
	}
	if h := dead.sent[0].Headers; h[HeaderOriginTopic] != "topic" || h[HeaderOriginOffset] != "5" || h[HeaderReason] != "new" {
		t.Errorf("headers = %v", h)
	}
}
