// Package grpc exposes user-service to other services.
package grpc

import (
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// AllowedCallers follows docs/pre-coding/06-security.md, section 1.
var AllowedCallers = grpcx.AllowedCallers{
	userv1.UserService_GetMe_FullMethodName:      {"gateway"},
	userv1.UserService_GetContact_FullMethodName: {"notification-service"},
}

// Server implements the RPCs of user-service.
type Server struct {
	userv1.UnimplementedUserServiceServer
}
