// Package grpc exposes auth-service to other services.
package grpc

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/usecase"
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
	auth *usecase.Auth
}

// NewServer returns the RPC handlers.
func NewServer(auth *usecase.Auth) *Server { return &Server{auth: auth} }

// Register implements authv1.AuthServiceServer.
func (s *Server) Register(ctx context.Context, req *authv1.RegisterRequest) (*authv1.RegisterResponse, error) {
	user, err := s.auth.Register(ctx, req.GetEmail(), req.GetPassword(), req.GetFullName())
	if err != nil {
		return nil, err
	}
	return &authv1.RegisterResponse{UserId: user.ID, Email: user.Email, FullName: user.FullName}, nil
}

// Login implements authv1.AuthServiceServer.
func (s *Server) Login(ctx context.Context, req *authv1.LoginRequest) (*authv1.LoginResponse, error) {
	tokens, err := s.auth.Login(ctx, req.GetEmail(), req.GetPassword())
	if err != nil {
		return nil, err
	}
	return &authv1.LoginResponse{Tokens: tokenPair(tokens)}, nil
}

// Refresh implements authv1.AuthServiceServer.
func (s *Server) Refresh(ctx context.Context, req *authv1.RefreshRequest) (*authv1.RefreshResponse, error) {
	tokens, err := s.auth.Refresh(ctx, req.GetRefreshToken())
	if err != nil {
		return nil, err
	}
	return &authv1.RefreshResponse{Tokens: tokenPair(tokens)}, nil
}

// Logout implements authv1.AuthServiceServer.
func (s *Server) Logout(ctx context.Context, req *authv1.LogoutRequest) (*authv1.LogoutResponse, error) {
	if err := s.auth.Logout(ctx, req.GetRefreshToken()); err != nil {
		return nil, err
	}
	return &authv1.LogoutResponse{}, nil
}

// GetAccount implements authv1.AuthServiceServer.
func (s *Server) GetAccount(ctx context.Context, req *authv1.GetAccountRequest) (*authv1.GetAccountResponse, error) {
	if uuid.Validate(req.GetUserId()) != nil {
		return nil, apperror.Invalid(apperror.Field{Name: "user_id", Reason: "uuid"})
	}
	user, err := s.auth.Account(ctx, req.GetUserId())
	if err != nil {
		return nil, err
	}
	return &authv1.GetAccountResponse{
		UserId: user.ID, Email: user.Email, FullName: user.FullName, CreatedAt: timestamppb.New(user.CreatedAt),
	}, nil
}

func tokenPair(t usecase.Tokens) *authv1.TokenPair {
	return &authv1.TokenPair{
		AccessToken:            t.Access,
		AccessExpiresInSeconds: int64(t.AccessTTL.Seconds()),
		RefreshToken:           t.Refresh,
		RefreshExpiresAt:       timestamppb.New(t.RefreshExpiresAt),
	}
}
