package grpcx

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	healthCacheTime    = time.Second
	healthCheckTimeout = time.Second
)

// healthServer answers the standard gRPC health check for the whole service.
// Watch stays unimplemented, because an open stream would delay shutdown.
type healthServer struct {
	healthpb.UnimplementedHealthServer

	ready    func(context.Context) error
	draining atomic.Bool

	mu      sync.Mutex
	checked time.Time
	err     error
}

func (h *healthServer) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	result := healthpb.HealthCheckResponse_SERVING
	if h.draining.Load() || h.check(ctx) != nil {
		result = healthpb.HealthCheckResponse_NOT_SERVING
	}
	return &healthpb.HealthCheckResponse{Status: result}, nil
}

// check reuses a recent result, so that many callers cannot flood the
// database with pings.
func (h *healthServer) check(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.checked.IsZero() && time.Since(h.checked) < healthCacheTime {
		return h.err
	}
	// A caller that gives up must not store a failure for everyone else.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), healthCheckTimeout)
	defer cancel()
	h.err = h.ready(ctx)
	h.checked = time.Now()
	return h.err
}

// Healthy reports whether the service behind conn is ready.
func Healthy(ctx context.Context, conn grpc.ClientConnInterface) bool {
	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	return err == nil && resp.GetStatus() == healthpb.HealthCheckResponse_SERVING
}
