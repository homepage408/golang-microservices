package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *recorder) closer(name string, err error) func(context.Context) error {
	return func(context.Context) error {
		r.add("close " + name)
		return err
	}
}

func newManager(timeout time.Duration) *Manager {
	return New(slog.New(slog.DiscardHandler), timeout)
}

func TestRunStopsComponentsThenClosesInReverse(t *testing.T) {
	t.Parallel()
	var rec recorder
	ctx, cancel := context.WithCancel(t.Context())

	m := newManager(5 * time.Second)
	m.OnClose("db", rec.closer("db", nil))
	m.OnClose("redis", rec.closer("redis", nil))
	m.Go("server", func(ctx context.Context) error {
		cancel()
		<-ctx.Done()
		rec.add("server stopped")
		return ctx.Err()
	})

	if err := m.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := []string{"server stopped", "close redis", "close db"}
	if !slices.Equal(rec.events, want) {
		t.Errorf("events = %v, want %v", rec.events, want)
	}
}

func TestRunClosesEverythingWhenACloserFails(t *testing.T) {
	t.Parallel()
	var rec recorder
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	errRedis := errors.New("redis failed")
	m := newManager(5 * time.Second)
	m.OnClose("db", rec.closer("db", nil))
	m.OnClose("redis", rec.closer("redis", errRedis))
	m.OnClose("kafka", rec.closer("kafka", nil))

	if err := m.Run(ctx); !errors.Is(err, errRedis) {
		t.Errorf("Run() error = %v, want %v", err, errRedis)
	}
	want := []string{"close kafka", "close redis", "close db"}
	if !slices.Equal(rec.events, want) {
		t.Errorf("events = %v, want %v", rec.events, want)
	}
}

func TestRunShutsDownWhenAComponentStops(t *testing.T) {
	t.Parallel()
	errBoom := errors.New("boom")
	tests := []struct {
		name string
		run  func(context.Context) error
		want string
	}{
		{"error", func(context.Context) error { return errBoom }, "boom"},
		{"panic", func(context.Context) error { panic("boom") }, "panic: boom"},
		{"returns too early", func(context.Context) error { return nil }, "stopped unexpectedly"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var rec recorder
			m := newManager(5 * time.Second)
			m.OnClose("db", rec.closer("db", nil))
			m.Go("failing", tt.run)
			m.Go("healthy", func(ctx context.Context) error {
				<-ctx.Done()
				rec.add("healthy stopped")
				return nil
			})

			err := m.Run(t.Context())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Run() error = %v, want it to contain %q", err, tt.want)
			}
			if want := []string{"healthy stopped", "close db"}; !slices.Equal(rec.events, want) {
				t.Errorf("events = %v, want %v", rec.events, want)
			}
		})
	}
}

func TestRunGivesUpOnHangingParts(t *testing.T) {
	t.Parallel()
	var rec recorder
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	m := newManager(50 * time.Millisecond)
	m.OnClose("db", rec.closer("db", nil))
	m.OnClose("hanging", func(context.Context) error { <-release; return nil })
	m.Go("stuck", func(context.Context) error { <-release; return nil })

	err := m.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "did not stop") || !strings.Contains(err.Error(), "close hanging") {
		t.Errorf("Run() error = %v", err)
	}
	if !slices.Contains(rec.events, "close db") {
		t.Error("db was not closed after another closer hung")
	}
}

// Not parallel: it sends a real signal to the test process.
func TestRunStopsOnSIGTERM(t *testing.T) {
	m := newManager(5 * time.Second)
	m.Go("server", func(ctx context.Context) error {
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	})
	if err := m.Run(t.Context()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
}
