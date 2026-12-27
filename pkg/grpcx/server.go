package grpcx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"time"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
)

// Payment webhooks carry up to 1 MiB of raw body; everything else is far
// smaller.
const maxRequestBytes = 2 << 20

// ServerOptions configures a Server.
type ServerOptions struct {
	Addr string
	TLS  TLSConfig
	Log  *slog.Logger
	// Allowed must list every registered RPC.
	Allowed AllowedCallers
	// Ready checks what the service cannot work without. It backs the gRPC
	// health check.
	Ready func(context.Context) error
	// DrainTimeout limits how long running calls may take during shutdown.
	DrainTimeout time.Duration
}

// Server is a gRPC server with a health check.
type Server struct {
	grpc   *grpc.Server
	health *healthServer
	opts   ServerOptions
}

// NewServer returns a server. Register the service on Registrar, then pass Run
// to the lifecycle manager.
func NewServer(opts ServerOptions) (*Server, error) {
	creds, err := opts.TLS.serverCredentials()
	if err != nil {
		return nil, err
	}
	if !opts.TLS.Enabled() {
		opts.Log.Warn("gRPC runs without TLS, callers are not verified")
	}
	s := &Server{
		opts:   opts,
		health: &healthServer{ready: opts.Ready},
		grpc: grpc.NewServer(
			grpc.Creds(creds),
			grpc.MaxRecvMsgSize(maxRequestBytes),
			grpc.ConnectionTimeout(10*time.Second),
			grpc.KeepaliveParams(keepalive.ServerParameters{
				// Clients reconnect now and then, which spreads them over new
				// replicas.
				MaxConnectionAge:      30 * time.Minute,
				MaxConnectionAgeGrace: 30 * time.Second,
				Time:                  time.Minute,
				Timeout:               20 * time.Second,
			}),
			grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second}),
			grpc.ChainUnaryInterceptor(
				contextInterceptor,
				loggingInterceptor(opts.Log),
				recoveryInterceptor(opts.Log),
				callerInterceptor(opts.Allowed, opts.TLS.Enabled()),
			),
		),
	}
	healthpb.RegisterHealthServer(s.grpc, s.health)
	return s, nil
}

// Registrar is where generated Register functions add their service.
func (s *Server) Registrar() grpc.ServiceRegistrar { return s.grpc }

// Run listens on the configured address and serves until ctx is done. Without
// TLS it only accepts a loopback address.
func (s *Server) Run(ctx context.Context) error {
	if !s.opts.TLS.Enabled() && !isLoopback(s.opts.Addr) {
		return fmt.Errorf("refusing to listen on %q without TLS, because callers are not verified: "+
			"use a loopback address such as 127.0.0.1:50051, or configure TLS", s.opts.Addr)
	}
	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", s.opts.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	return s.Serve(ctx, lis)
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && ip.Unmap().IsLoopback()
}

// Serve accepts connections on lis until ctx is done, then finishes the calls
// in progress.
func (s *Server) Serve(ctx context.Context, lis net.Listener) error {
	if err := s.checkAllowed(); err != nil {
		return errors.Join(err, lis.Close())
	}
	served := make(chan error, 1)
	go func() { served <- s.grpc.Serve(lis) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	s.health.draining.Store(true)
	force := time.AfterFunc(s.opts.DrainTimeout, s.grpc.Stop)
	defer force.Stop()
	s.grpc.GracefulStop()
	if err := <-served; !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

// checkAllowed finds RPCs that were added without deciding who may call them.
func (s *Server) checkAllowed() error {
	var errs []error
	for name, info := range s.grpc.GetServiceInfo() {
		if name == healthpb.Health_ServiceDesc.ServiceName {
			continue
		}
		for _, method := range info.Methods {
			full := "/" + name + "/" + method.Name
			if len(s.opts.Allowed[full]) == 0 {
				errs = append(errs, fmt.Errorf("no allowed callers for %s", full))
			}
		}
	}
	return errors.Join(errs...)
}
