package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/usecase"
)

// Sessions implements usecase.Sessions. All deadlines use the clock of the
// database, so that every replica agrees on them.
type Sessions struct{ db *pgxpool.Pool }

// NewSessions returns a repository that uses db.
func NewSessions(db *pgxpool.Pool) *Sessions { return &Sessions{db} }

// Start implements usecase.Sessions. The first token gives its ID to the
// family.
func (r *Sessions) Start(ctx context.Context, userID string, token domain.NewToken, lifetime, maxLifetime time.Duration) (time.Time, error) {
	var expiresAt time.Time
	err := r.db.QueryRow(ctx, `
		INSERT INTO refresh_tokens (id, user_id, family_id, token_hash, expires_at, family_expires_at)
		VALUES ($1, $2, $1, $3,
		        now() + LEAST(make_interval(secs => $4), make_interval(secs => $5)),
		        now() + make_interval(secs => $5))
		RETURNING expires_at`,
		token.ID, userID, token.Hash[:], lifetime.Seconds(), maxLifetime.Seconds()).Scan(&expiresAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("start session: %w", err)
	}
	return expiresAt, nil
}

// DeleteExpired removes all tokens of up to limit sessions that could not be
// continued for more than 7 days, and returns the number of tokens. Until then,
// a stolen token is still recognized. Sessions are removed as a whole.
func (r *Sessions) DeleteExpired(ctx context.Context, limit int) (int64, error) {
	tag, err := r.db.Exec(ctx, `
		DELETE FROM refresh_tokens WHERE family_id IN (
			SELECT DISTINCT family_id FROM refresh_tokens
			 WHERE family_expires_at < now() - interval '7 days'
			 LIMIT $1)`, limit)
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// InTx implements usecase.Sessions.
func (r *Sessions) InTx(ctx context.Context, fn func(usecase.SessionTx) error) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error { return fn(sessionTx{tx}) })
}

type sessionTx struct{ tx pgx.Tx }

func (s sessionTx) LockFamily(ctx context.Context, hash domain.TokenHash) (string, error) {
	var familyID string
	err := s.tx.QueryRow(ctx, `SELECT family_id FROM refresh_tokens WHERE token_hash = $1`, hash[:]).Scan(&familyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("find token family: %w", err)
	}
	if _, err := s.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, familyID); err != nil {
		return "", fmt.Errorf("lock token family: %w", err)
	}
	return familyID, nil
}

func (s sessionTx) Use(ctx context.Context, hash domain.TokenHash, replacedBy string) (domain.UsedToken, bool, error) {
	var used domain.UsedToken
	err := s.tx.QueryRow(ctx, `
		UPDATE refresh_tokens
		   SET is_revoked = true, revoked_at = now(), revoked_reason = 'rotated', replaced_by = $2
		 WHERE token_hash = $1 AND NOT is_revoked AND expires_at > now()
		RETURNING user_id, family_id, family_expires_at`,
		hash[:], replacedBy).Scan(&used.UserID, &used.FamilyID, &used.FamilyExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.UsedToken{}, false, nil
	}
	if err != nil {
		return domain.UsedToken{}, false, fmt.Errorf("use token: %w", err)
	}
	return used, true, nil
}

func (s sessionTx) IsRevoked(ctx context.Context, hash domain.TokenHash) (bool, error) {
	var revoked bool
	err := s.tx.QueryRow(ctx, `SELECT is_revoked FROM refresh_tokens WHERE token_hash = $1`, hash[:]).Scan(&revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // removed by the cleanup job
	}
	return revoked, err
}

func (s sessionTx) User(ctx context.Context, id string) (domain.User, error) {
	return queryUser(ctx, s.tx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id)
}

func (s sessionTx) Continue(ctx context.Context, used domain.UsedToken, token domain.NewToken, lifetime time.Duration) (time.Time, error) {
	var expiresAt time.Time
	err := s.tx.QueryRow(ctx, `
		INSERT INTO refresh_tokens (id, user_id, family_id, token_hash, expires_at, family_expires_at)
		VALUES ($1, $2, $3, $4, LEAST(now() + make_interval(secs => $5), $6), $6)
		RETURNING expires_at`,
		token.ID, used.UserID, used.FamilyID, token.Hash[:], lifetime.Seconds(), used.FamilyExpiresAt).Scan(&expiresAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("continue session: %w", err)
	}
	return expiresAt, nil
}

func (s sessionTx) RevokeFamily(ctx context.Context, familyID string, reason domain.RevokeReason) error {
	_, err := s.tx.Exec(ctx, `
		UPDATE refresh_tokens SET is_revoked = true, revoked_at = now(), revoked_reason = $2
		 WHERE family_id = $1 AND NOT is_revoked`, familyID, reason)
	if err != nil {
		return fmt.Errorf("revoke token family: %w", err)
	}
	return nil
}
