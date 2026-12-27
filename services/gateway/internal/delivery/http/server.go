package http

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"

	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// Readiness reports whether the gateway can do useful work: it is not shutting
// down and at least one service behind it is healthy.
type Readiness struct {
	services map[string]grpc.ClientConnInterface
	draining atomic.Bool
}

// NewReadiness watches the given services, keyed by their public name.
func NewReadiness(services map[string]grpc.ClientConnInterface) *Readiness {
	return &Readiness{services: services}
}

func (r *Readiness) handle(c *gin.Context) {
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		statuses = make(map[string]string, len(r.services))
		anyUp    bool
	)
	for name, conn := range r.services {
		wg.Go(func() {
			up := grpcx.Healthy(c.Request.Context(), conn)
			mu.Lock()
			defer mu.Unlock()
			statuses[name] = "down"
			if up {
				statuses[name] = "up"
				anyUp = true
			}
		})
	}
	wg.Wait()

	status, code := "ready", http.StatusOK
	if !anyUp || r.draining.Load() {
		status, code = "not_ready", http.StatusServiceUnavailable
	}
	writeData(c, code, gin.H{"status": status, "services": statuses})
}

// Server runs the HTTP API.
type Server struct {
	http         *http.Server
	readiness    *Readiness
	drainTimeout time.Duration
}

// NewServer returns a server for handler. drainTimeout limits how long running
// requests may take during shutdown.
func NewServer(addr string, handler http.Handler, readiness *Readiness, drainTimeout time.Duration) *Server {
	return &Server{
		readiness:    readiness,
		drainTimeout: drainTimeout,
		http: &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			// Longer than the slowest RPC, which takes up to 10 seconds.
			WriteTimeout:   20 * time.Second,
			IdleTimeout:    time.Minute,
			MaxHeaderBytes: 32 << 10,
		},
	}
}

// Run listens on the configured address and serves until ctx is done, then
// finishes the requests in progress.
func (s *Server) Run(ctx context.Context) error {
	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", s.http.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	served := make(chan error, 1)
	go func() { served <- s.http.Serve(lis) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	s.readiness.draining.Store(true)
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.drainTimeout)
	defer cancel()
	if err := s.http.Shutdown(drainCtx); err != nil {
		return errors.Join(fmt.Errorf("drain requests: %w", err), s.http.Close())
	}
	return nil
}
