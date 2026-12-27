// Package lifecycle runs the long-lived parts of a service and shuts them down
// in a defined order.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

type component struct {
	name string
	run  func(context.Context) error
}

type closer struct {
	name  string
	close func(context.Context) error
}

// Manager owns the components and resources of one process. Register
// everything first, then call Run once. It is not safe for concurrent use.
type Manager struct {
	log        *slog.Logger
	timeout    time.Duration
	components []component
	closers    []closer
}

// New returns a Manager that spends at most timeout on shutting down.
func New(log *slog.Logger, timeout time.Duration) *Manager {
	return &Manager{log: log, timeout: timeout}
}

// Go registers a component, such as a server or consumer. When its context is
// cancelled, run must finish the work in progress and return.
func (m *Manager) Go(name string, run func(context.Context) error) {
	m.components = append(m.components, component{name, run})
}

// OnClose registers a function that releases a resource. Resources are closed
// in reverse order, after all components have stopped.
func (m *Manager) OnClose(name string, fn func(context.Context) error) {
	m.closers = append(m.closers, closer{name, fn})
}

// Run starts all components and blocks until ctx is done, SIGINT or SIGTERM is
// received, or a component fails. It then shuts everything down. A second
// signal terminates the process immediately.
func (m *Manager) Run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		name string
		err  error
	}
	results := make(chan result, len(m.components))
	for _, c := range m.components {
		go func() { results <- result{c.name, runComponent(runCtx, c)} }()
	}
	m.log.Info("service started")

	var errs []error
	running := len(m.components)
	record := func(r result) {
		running--
		if r.err != nil && !errors.Is(r.err, context.Canceled) {
			errs = append(errs, fmt.Errorf("%s: %w", r.name, r.err))
		}
	}

	select {
	case <-ctx.Done():
		m.log.Info("shutdown requested")
	case r := <-results:
		record(r)
		if runCtx.Err() == nil {
			m.log.Error("component stopped unexpectedly", "component", r.name, "error", r.err)
			if r.err == nil {
				errs = append(errs, fmt.Errorf("%s: stopped unexpectedly", r.name))
			}
		}
	}

	// Restore default signal handling, so that a second signal kills the process.
	stop()
	cancel()

	// The parent context is already done here; shutdown gets its own deadline.
	closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), m.timeout)
	defer cancelClose()

	for running > 0 {
		select {
		case r := <-results:
			record(r)
		case <-closeCtx.Done():
			errs = append(errs, fmt.Errorf("%d component(s) did not stop within %s", running, m.timeout))
			running = 0
		}
	}

	errs = append(errs, m.Close(closeCtx))
	err := errors.Join(errs...)
	if err != nil {
		m.log.Error("service stopped with errors", "error", err)
		return err
	}
	m.log.Info("service stopped")
	return nil
}

// Close releases all registered resources in reverse order. Run calls it; use
// it directly only when startup fails before Run.
func (m *Manager) Close(ctx context.Context) error {
	var errs []error
	for i := len(m.closers) - 1; i >= 0; i-- {
		c := m.closers[i]
		if err := closeWithin(ctx, c); err != nil {
			errs = append(errs, fmt.Errorf("close %s: %w", c.name, err))
		}
	}
	m.closers = nil
	return errors.Join(errs...)
}

// closeWithin stops waiting for a hanging closer once ctx is done, so that the
// remaining resources still get their turn.
func closeWithin(ctx context.Context, c closer) error {
	done := make(chan error, 1)
	go func() { done <- c.close(ctx) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// Prefer the result when both are ready.
		select {
		case err := <-done:
			return err
		case <-time.After(100 * time.Millisecond):
			return ctx.Err()
		}
	}
}

func runComponent(ctx context.Context, c component) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return c.run(ctx)
}
