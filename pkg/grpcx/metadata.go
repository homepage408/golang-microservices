package grpcx

import (
	"context"
	"log/slog"

	"google.golang.org/grpc/metadata"

	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/pkg/requestid"
)

const (
	requestIDKey = "x-request-id"
	userIDKey    = "x-user-id"
	userRoleKey  = "x-user-role"
	clientIPKey  = "x-client-ip"
)

// Identity describes who sent the original request. Only the gateway creates
// it, after verifying the access token; services pass it on unchanged.
type Identity struct {
	// UserID and Role are empty for requests without a login.
	UserID string
	Role   string
	// ClientIP is meant for security logs.
	ClientIP string
}

type identityKey struct{}

// WithIdentity returns a context whose outgoing calls carry id.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// IdentityFrom returns the identity of the current request.
func IdentityFrom(ctx context.Context) Identity {
	id, _ := ctx.Value(identityKey{}).(Identity)
	return id
}

// outgoing replaces all metadata by the values known to be good, so that
// nothing from an incoming request is forwarded by accident.
func outgoing(ctx context.Context) context.Context {
	id := IdentityFrom(ctx)
	md := metadata.MD{}
	for key, value := range map[string]string{
		requestIDKey: requestid.FromContext(ctx),
		userIDKey:    id.UserID,
		userRoleKey:  id.Role,
		clientIPKey:  id.ClientIP,
	} {
		if value != "" {
			md.Set(key, value)
		}
	}
	return metadata.NewOutgoingContext(ctx, md)
}

// incoming moves the metadata of a call into the context.
func incoming(ctx context.Context) context.Context {
	ctx = requestid.NewContext(ctx, requestid.Ensure(single(ctx, requestIDKey)))
	id := Identity{
		UserID:   single(ctx, userIDKey),
		Role:     single(ctx, userRoleKey),
		ClientIP: single(ctx, clientIPKey),
	}
	if id.ClientIP != "" {
		ctx = logger.With(ctx, slog.String("ip", id.ClientIP))
	}
	return WithIdentity(ctx, id)
}

// single ignores keys with several values, because it is unclear which of them
// is the right one.
func single(ctx context.Context, key string) string {
	if values := metadata.ValueFromIncomingContext(ctx, key); len(values) == 1 {
		return values[0]
	}
	return ""
}
