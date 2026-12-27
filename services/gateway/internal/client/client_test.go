package client

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// startUnavailable answers every RPC with UNAVAILABLE and counts the attempts.
func startUnavailable(t *testing.T) (addr string, attempts *atomic.Int32) {
	t.Helper()
	attempts = &atomic.Int32{}
	server := grpc.NewServer(grpc.UnaryInterceptor(
		func(context.Context, any, *grpc.UnaryServerInfo, grpc.UnaryHandler) (any, error) {
			attempts.Add(1)
			return nil, status.Error(codes.Unavailable, "restarting")
		}))
	authv1.RegisterAuthServiceServer(server, authv1.UnimplementedAuthServiceServer{})
	userv1.RegisterUserServiceServer(server, userv1.UnimplementedUserServiceServer{})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	return lis.Addr().String(), attempts
}

func TestOnlyReadsAreRetried(t *testing.T) {
	t.Parallel()
	addr, attempts := startUnavailable(t)
	authConn, err := NewAuth(addr, grpcx.TLSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = authConn.Close() })
	userConn, err := NewUser(addr, grpcx.TLSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = userConn.Close() })
	auth, user := authv1.NewAuthServiceClient(authConn), userv1.NewUserServiceClient(userConn)

	ctx := t.Context()
	for _, tt := range []struct {
		name string
		call func() error
		want int32
	}{
		{"Refresh", func() error { _, err := auth.Refresh(ctx, &authv1.RefreshRequest{}); return err }, 1},
		{"Login", func() error { _, err := auth.Login(ctx, &authv1.LoginRequest{}); return err }, 1},
		{"Register", func() error { _, err := auth.Register(ctx, &authv1.RegisterRequest{}); return err }, 1},
		{"Logout", func() error { _, err := auth.Logout(ctx, &authv1.LogoutRequest{}); return err }, 1},
		{"GetMe", func() error { _, err := user.GetMe(ctx, &userv1.GetMeRequest{}); return err }, 3},
	} {
		attempts.Store(0)
		if got := apperror.From(tt.call()).Code; got != apperror.ServiceUnavailable {
			t.Errorf("%s: code = %s, want %s", tt.name, got, apperror.ServiceUnavailable)
		}
		if got := attempts.Load(); got != tt.want {
			t.Errorf("%s was sent %d times, want %d", tt.name, got, tt.want)
		}
	}
}
