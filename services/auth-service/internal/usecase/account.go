package usecase

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
)

// Register creates an account with the role "user".
func (a *Auth) Register(ctx context.Context, email, password, fullName string) (domain.User, error) {
	email, fullName = domain.NormalizeEmail(email), strings.TrimSpace(fullName)
	if problems := slices.Concat(domain.CheckNewEmail(email), domain.CheckNewPassword(password), domain.CheckFullName(fullName)); len(problems) > 0 {
		return domain.User{}, invalid(problems)
	}

	// Hashing is slow, so it happens before a database connection is taken.
	hash, err := a.passwords.Hash(ctx, password)
	if err != nil {
		return domain.User{}, err
	}
	user, err := a.users.Create(ctx, email, hash, fullName)
	if errors.Is(err, domain.ErrEmailTaken) {
		return domain.User{}, apperror.New(apperror.EmailAlreadyRegistered)
	}
	if err != nil {
		return domain.User{}, err
	}
	a.log.InfoContext(ctx, "user registered", "user_id", user.ID)
	return user, nil
}

// Account returns an account by ID.
func (a *Auth) Account(ctx context.Context, id string) (domain.User, error) {
	user, err := a.users.ByID(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.User{}, apperror.New(apperror.NotFound)
	}
	return user, err
}
