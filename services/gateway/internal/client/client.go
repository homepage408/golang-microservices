// Package client connects the gateway to the services behind it.
package client

import (
	"time"

	"google.golang.org/grpc"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// NewAuth connects to auth-service.
func NewAuth(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "auth-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			authv1.AuthService_Register_FullMethodName: {Timeout: 5 * time.Second},
			authv1.AuthService_Login_FullMethodName:    {Timeout: 5 * time.Second},
			// Never retry: a second attempt with the same token counts as theft
			// and ends the session.
			authv1.AuthService_Refresh_FullMethodName: {Timeout: 3 * time.Second},
			authv1.AuthService_Logout_FullMethodName:  {Timeout: 3 * time.Second},
		},
	})
}

// NewUser connects to user-service.
func NewUser(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "user-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			userv1.UserService_GetMe_FullMethodName: {Timeout: 2 * time.Second, Retry: true},
		},
	})
}
