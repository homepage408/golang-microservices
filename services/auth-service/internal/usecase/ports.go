// Package usecase holds the business logic of auth-service.
package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"time"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
)

// Users stores accounts. Lookups return domain.ErrNotFound.
type Users interface {
	// Create also records the user.registered event, in the same transaction.
	// It returns domain.ErrEmailTaken when the email exists.
	Create(ctx context.Context, email, passwordHash, fullName string) (domain.User, error)
	ByEmail(ctx context.Context, email string) (domain.User, error)
	ByID(ctx context.Context, id string) (domain.User, error)
	UpdatePasswordHash(ctx context.Context, id, oldHash, newHash string) error
}

// Sessions stores refresh tokens, grouped in one family per login.
type Sessions interface {
	Start(ctx context.Context, userID string, token domain.NewToken, lifetime, maxLifetime time.Duration) (expiresAt time.Time, err error)
	// InTx commits when fn returns nil, and rolls back otherwise.
	InTx(ctx context.Context, fn func(SessionTx) error) error
}

// SessionTx changes the family of one token.
type SessionTx interface {
	// LockFamily finds the family of a token and blocks all other changes to it
	// until the transaction ends. It returns domain.ErrNotFound for unknown
	// tokens.
	LockFamily(ctx context.Context, hash domain.TokenHash) (familyID string, err error)
	// Use marks a token as rotated. ok is false when it is revoked or expired.
	Use(ctx context.Context, hash domain.TokenHash, replacedBy string) (used domain.UsedToken, ok bool, err error)
	IsRevoked(ctx context.Context, hash domain.TokenHash) (bool, error)
	User(ctx context.Context, id string) (domain.User, error)
	// Continue adds a token to an existing family.
	Continue(ctx context.Context, used domain.UsedToken, token domain.NewToken, lifetime time.Duration) (expiresAt time.Time, err error)
	RevokeFamily(ctx context.Context, familyID string, reason domain.RevokeReason) error
}

// Passwords hashes and checks passwords.
type Passwords interface {
	Hash(ctx context.Context, password string) (string, error)
	Verify(ctx context.Context, password, hash string) (match, outdated bool, err error)
	Dummy() string
}

// Signer issues access tokens.
type Signer interface {
	Sign(userID, role string) (token string, ttl time.Duration, err error)
}

// Settings are the lifetimes of refresh tokens.
type Settings struct {
	// TokenTTL is how long a session survives without a refresh.
	TokenTTL time.Duration
	// FamilyTTL is the longest a session can last.
	FamilyTTL time.Duration
}

// Auth implements all use cases of the service.
type Auth struct {
	users     Users
	sessions  Sessions
	passwords Passwords
	signer    Signer
	settings  Settings
	log       *slog.Logger
}

// New returns the use cases.
func New(users Users, sessions Sessions, passwords Passwords, signer Signer, settings Settings, log *slog.Logger) *Auth {
	return &Auth{users, sessions, passwords, signer, settings, log}
}

// Tokens is what a client gets for a login or refresh.
type Tokens struct {
	Access           string
	AccessTTL        time.Duration
	Refresh          string
	RefreshExpiresAt time.Time
}

func (a *Auth) tokens(user domain.User, refresh string, expiresAt time.Time) (Tokens, error) {
	access, ttl, err := a.signer.Sign(user.ID, string(user.Role))
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{Access: access, AccessTTL: ttl, Refresh: refresh, RefreshExpiresAt: expiresAt}, nil
}

func invalid(problems []domain.Problem) error {
	fields := make([]apperror.Field, len(problems))
	for i, p := range problems {
		fields[i] = apperror.Field{Name: p.Field, Reason: p.Rule}
	}
	return apperror.Invalid(fields...)
}

// emailHash lets logs connect attempts on one address without storing it.
func emailHash(email string) string {
	sum := sha256.Sum256([]byte(email))
	return hex.EncodeToString(sum[:8])
}
