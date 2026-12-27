// Package usecase holds the business logic of user-service.
package usecase

import (
	"context"
	"errors"
	"log/slog"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/services/user-service/internal/domain"
)

// Repository stores profiles.
type Repository interface {
	// ByID returns domain.ErrNotFound for unknown users.
	ByID(ctx context.Context, userID string) (domain.Profile, error)
	// Add stores a profile. It keeps the existing one, because the same user
	// can arrive through an event and through a request.
	Add(ctx context.Context, p domain.Profile) error
}

// Cache holds copies of profiles. It never fails: without a cache, requests
// are only slower.
type Cache interface {
	Get(ctx context.Context, userID string) (domain.Profile, bool)
	Set(ctx context.Context, p domain.Profile)
}

// Accounts reads from auth-service. It returns domain.ErrNotFound for unknown
// users.
type Accounts interface {
	ByID(ctx context.Context, userID string) (domain.Profile, error)
}

// Profiles implements the use cases of the service.
type Profiles struct {
	repo     Repository
	cache    Cache
	accounts Accounts
	log      *slog.Logger
}

// New returns the use cases.
func New(repo Repository, cache Cache, accounts Accounts, log *slog.Logger) *Profiles {
	return &Profiles{repo, cache, accounts, log}
}

// Get returns a profile. Profiles are created from an event shortly after
// registration; until then the data comes from auth-service.
func (s *Profiles) Get(ctx context.Context, userID string) (domain.Profile, error) {
	if p, ok := s.cache.Get(ctx, userID); ok {
		return p, nil
	}
	p, err := s.repo.ByID(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		p, err = s.fromAccount(ctx, userID)
	}
	if err != nil {
		return domain.Profile{}, err
	}
	s.cache.Set(ctx, p)
	return p, nil
}

func (s *Profiles) fromAccount(ctx context.Context, userID string) (domain.Profile, error) {
	p, err := s.accounts.ByID(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Profile{}, apperror.New(apperror.NotFound)
	}
	if err != nil {
		return domain.Profile{}, err
	}
	if err := s.repo.Add(ctx, p); err != nil {
		return domain.Profile{}, err
	}
	s.log.InfoContext(ctx, "profile created from account", "user_id", userID)
	return p, nil
}
