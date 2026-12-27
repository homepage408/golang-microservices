package usecase

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
)

// Login starts a session. Every reason for a refusal gets the same answer, so
// that nobody can find out which emails are registered.
func (a *Auth) Login(ctx context.Context, email, password string) (Tokens, error) {
	email = domain.NormalizeEmail(email)
	if problems := slices.Concat(domain.CheckEmail(email), domain.CheckPassword(password)); len(problems) > 0 {
		return Tokens{}, invalid(problems)
	}

	user, err := a.users.ByEmail(ctx, email)
	known := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return Tokens{}, err
	}
	hash := user.PasswordHash
	if !known {
		// Without this, unknown emails would be answered noticeably faster.
		hash = a.passwords.Dummy()
	}
	match, outdated, err := a.passwords.Verify(ctx, password, hash)
	if err != nil {
		return Tokens{}, err
	}
	if !known || !match || !user.Active {
		a.log.WarnContext(ctx, "login failed", "email_hash", emailHash(email), "user_id", user.ID,
			"known", known, "password_ok", match, "active", user.Active)
		return Tokens{}, apperror.New(apperror.InvalidCredentials)
	}
	if outdated {
		a.renewHash(ctx, user, password)
	}

	refresh, refreshHash := domain.GenerateToken()
	id, err := uuid.NewV7()
	if err != nil {
		return Tokens{}, err
	}
	expiresAt, err := a.sessions.Start(ctx, user.ID, domain.NewToken{ID: id.String(), Hash: refreshHash}, a.settings.TokenTTL, a.settings.FamilyTTL)
	if err != nil {
		return Tokens{}, err
	}
	a.log.InfoContext(ctx, "login succeeded", "user_id", user.ID)
	return a.tokens(user, refresh, expiresAt)
}

// renewHash upgrades a hash made with old parameters. The login does not
// depend on it.
func (a *Auth) renewHash(ctx context.Context, user domain.User, password string) {
	hash, err := a.passwords.Hash(ctx, password)
	if err == nil {
		err = a.users.UpdatePasswordHash(ctx, user.ID, user.PasswordHash, hash)
	}
	if err != nil {
		a.log.WarnContext(ctx, "password hash not renewed", "user_id", user.ID, "error", err)
	}
}

// Refresh exchanges a refresh token for a new pair. Each token works once: a
// second use means that somebody has a copy, and ends the whole session.
func (a *Auth) Refresh(ctx context.Context, token string) (Tokens, error) {
	hash, ok := domain.HashToken(token)
	if !ok {
		return Tokens{}, apperror.New(apperror.InvalidRefreshToken)
	}
	refresh, refreshHash := domain.GenerateToken()
	id, err := uuid.NewV7()
	if err != nil {
		return Tokens{}, err
	}

	var (
		user      domain.User
		familyID  string
		expiresAt time.Time
		rejected  domain.RevokeReason
		accepted  bool
	)
	// A refusal must not be returned as an error in here: that would roll back
	// the revocation of the session.
	err = a.sessions.InTx(ctx, func(tx SessionTx) error {
		var err error
		if familyID, err = tx.LockFamily(ctx, hash); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return nil
			}
			return err
		}
		used, ok, err := tx.Use(ctx, hash, id.String())
		if err != nil {
			return err
		}
		if !ok {
			revoked, err := tx.IsRevoked(ctx, hash)
			if err != nil || !revoked {
				return err // expired, nothing to revoke
			}
			rejected = domain.RevokedByReuse
			return tx.RevokeFamily(ctx, familyID, rejected)
		}
		if user, err = tx.User(ctx, used.UserID); err != nil {
			return err
		}
		if !user.Active {
			rejected = domain.RevokedDisabled
			return tx.RevokeFamily(ctx, familyID, rejected)
		}
		expiresAt, err = tx.Continue(ctx, used, domain.NewToken{ID: id.String(), Hash: refreshHash}, a.settings.TokenTTL)
		accepted = err == nil
		return err
	})
	if err != nil {
		return Tokens{}, err
	}
	switch rejected {
	case domain.RevokedByReuse:
		a.log.WarnContext(ctx, "refresh_token_reuse", "family_id", familyID)
	case domain.RevokedDisabled:
		a.log.WarnContext(ctx, "refresh by disabled user", "user_id", user.ID, "family_id", familyID)
	}
	if !accepted {
		return Tokens{}, apperror.New(apperror.InvalidRefreshToken)
	}
	return a.tokens(user, refresh, expiresAt)
}

// Logout ends the session of a token. It succeeds for unknown tokens too, so
// that clients can repeat it.
func (a *Auth) Logout(ctx context.Context, token string) error {
	hash, ok := domain.HashToken(token)
	if !ok {
		return nil
	}
	var familyID string
	err := a.sessions.InTx(ctx, func(tx SessionTx) error {
		var err error
		if familyID, err = tx.LockFamily(ctx, hash); err != nil {
			return err
		}
		return tx.RevokeFamily(ctx, familyID, domain.RevokedByLogout)
	})
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	a.log.InfoContext(ctx, "logout", "family_id", familyID)
	return nil
}
