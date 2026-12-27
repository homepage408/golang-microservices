// Package grpc exposes user-service to other services.
package grpc

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/services/user-service/internal/usecase"
)

// AllowedCallers follows docs/pre-coding/06-security.md, section 1.
var AllowedCallers = grpcx.AllowedCallers{
	userv1.UserService_GetMe_FullMethodName:      {"gateway"},
	userv1.UserService_GetContact_FullMethodName: {"notification-service"},
}

// Server implements the RPCs of user-service.
type Server struct {
	userv1.UnimplementedUserServiceServer
	profiles *usecase.Profiles
}

// NewServer returns the RPC handlers.
func NewServer(profiles *usecase.Profiles) *Server { return &Server{profiles: profiles} }

// GetMe implements userv1.UserServiceServer. The user is always the one who is
// logged in; there is no way to ask for somebody else.
func (s *Server) GetMe(ctx context.Context, _ *userv1.GetMeRequest) (*userv1.GetMeResponse, error) {
	userID := grpcx.IdentityFrom(ctx).UserID
	if uuid.Validate(userID) != nil {
		return nil, apperror.New(apperror.InvalidAccessToken)
	}
	p, err := s.profiles.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &userv1.GetMeResponse{
		UserId: p.UserID, Email: p.Email, FullName: p.FullName, CreatedAt: timestamppb.New(p.CreatedAt),
	}, nil
}
