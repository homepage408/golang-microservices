// Package authclient reads accounts from auth-service.
package authclient

import (
	"context"
	"time"

	"google.golang.org/grpc"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/services/user-service/internal/domain"
)

// Dial connects to auth-service.
func Dial(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "auth-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			// Shorter than the 2 seconds the gateway allows for GetMe.
			authv1.AuthService_GetAccount_FullMethodName: {Timeout: 1500 * time.Millisecond, Retry: true},
		},
	})
}

// Accounts implements usecase.Accounts.
type Accounts struct{ client authv1.AuthServiceClient }

// New returns a reader that uses conn.
func New(conn grpc.ClientConnInterface) *Accounts {
	return &Accounts{authv1.NewAuthServiceClient(conn)}
}

// ByID implements usecase.Accounts.
func (a *Accounts) ByID(ctx context.Context, userID string) (domain.Profile, error) {
	resp, err := a.client.GetAccount(ctx, &authv1.GetAccountRequest{UserId: userID})
	if err != nil {
		if apperror.From(err).Code == apperror.NotFound {
			return domain.Profile{}, domain.ErrNotFound
		}
		return domain.Profile{}, err
	}
	return domain.Profile{
		UserID: resp.GetUserId(), Email: resp.GetEmail(), FullName: resp.GetFullName(),
		CreatedAt: resp.GetCreatedAt().AsTime(),
	}, nil
}
