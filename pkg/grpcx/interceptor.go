package grpcx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/homepage408/golang-microservices/pkg/apperror"
)

// AllowedCallers lists, for every RPC by full method name, the services that
// may call it.
type AllowedCallers map[string][]string

func contextInterceptor(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	return next(incoming(ctx), req)
}

// loggingInterceptor writes one line per call and replaces the error by its
// client-facing form. The cause of an error is only visible here.
func loggingInterceptor(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := next(ctx, req)

		var rejected rejectedCaller
		isRejected := errors.As(err, &rejected)
		final := status.New(codes.OK, "")
		switch {
		case isRejected:
			// Not an *apperror.Error: a rejected service is a deployment
			// mistake, and must not look like a user without permission.
			final = status.New(codes.PermissionDenied, "caller is not allowed")
		case err != nil:
			final = apperror.ToStatus(err)
		}

		attrs := []slog.Attr{
			slog.String("rpc", info.FullMethod),
			slog.String("status", final.Code().String()),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
		}
		level := slog.LevelInfo
		if err != nil {
			attrs = append(attrs, slog.String("error", err.Error()))
		}
		switch {
		case final.Code() == codes.Internal:
			level = slog.LevelError
		case final.Code() == codes.Unavailable, final.Code() == codes.DeadlineExceeded, isRejected:
			level = slog.LevelWarn
		case info.FullMethod == healthpb.Health_Check_FullMethodName:
			level = slog.LevelDebug
		}
		log.LogAttrs(ctx, level, "rpc handled", attrs...)

		return resp, final.Err()
	}
}

func recoveryInterceptor(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.ErrorContext(ctx, "panic recovered", "rpc", info.FullMethod, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
				resp, err = nil, apperror.Wrap(apperror.Internal, fmt.Errorf("panic: %v", r))
			}
		}()
		return next(ctx, req)
	}
}

type rejectedCaller struct{ callers []string }

func (e rejectedCaller) Error() string { return fmt.Sprintf("caller %q is not allowed", e.callers) }

// callerInterceptor rejects every RPC that is not listed. The caller itself is
// only known with mutual TLS; without it, which is limited to local, any caller
// may use the listed RPCs.
func callerInterceptor(allowed AllowedCallers, mutualTLS bool) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		if info.FullMethod == healthpb.Health_Check_FullMethodName {
			return next(ctx, req)
		}
		names, listed := allowed[info.FullMethod]
		if !listed {
			return nil, rejectedCaller{}
		}
		if mutualTLS {
			callers := callerNames(ctx)
			if !slices.ContainsFunc(callers, func(name string) bool { return slices.Contains(names, name) }) {
				return nil, rejectedCaller{callers}
			}
		}
		return next(ctx, req)
	}
}

func callerNames(ctx context.Context) []string {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) == 0 {
		return nil
	}
	return info.State.VerifiedChains[0][0].DNSNames
}

// clientInterceptor adds the metadata and turns errors into *apperror.Error.
func clientInterceptor(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	if err := invoke(outgoing(ctx), method, req, reply, cc, opts...); err != nil {
		return apperror.FromStatus(err)
	}
	return nil
}
