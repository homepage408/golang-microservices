// Package grpc exposes auth-service to other services.
package grpc

import (
	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// AllowedCallers follows docs/pre-coding/06-security.md, section 1.
var AllowedCallers = grpcx.AllowedCallers{
	authv1.AuthService_Register_FullMethodName:   {"gateway"},
	authv1.AuthService_Login_FullMethodName:      {"gateway"},
	authv1.AuthService_Refresh_FullMethodName:    {"gateway"},
	authv1.AuthService_Logout_FullMethodName:     {"gateway"},
	authv1.AuthService_GetAccount_FullMethodName: {"user-service"},
}

// Server implements the RPCs of auth-service.
type Server struct {
	authv1.UnimplementedAuthServiceServer
}
