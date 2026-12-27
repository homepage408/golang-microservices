// Package repository stores the data of auth-service in PostgreSQL.
package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/outbox"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
)

const (
	emailConstraint = "users_email_lower_key"
	uniqueViolation = "23505"

	userColumns = `id, email, password_hash, full_name, role, status = 'active', created_at`
)

// Users implements usecase.Users.
type Users struct{ db *pgxpool.Pool }

// NewUsers returns a repository that uses db.
func NewUsers(db *pgxpool.Pool) *Users { return &Users{db} }

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func queryUser(ctx context.Context, q querier, sql string, args ...any) (domain.User, error) {
	var u domain.User
	err := q.QueryRow(ctx, sql, args...).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Role, &u.Active, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("query user: %w", err)
	}
	return u, nil
}

// Create implements usecase.Users.
func (r *Users) Create(ctx context.Context, email, passwordHash, fullName string) (domain.User, error) {
	eventID, err := uuid.NewV7()
	if err != nil {
		return domain.User{}, err
	}
	var user domain.User
	err = pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var err error
		user, err = queryUser(ctx, tx,
			`INSERT INTO users (email, password_hash, full_name) VALUES ($1, $2, $3) RETURNING `+userColumns,
			email, passwordHash, fullName)
		if err != nil {
			return err
		}
		return outbox.Write(ctx, tx, outbox.Event{
			ID: eventID.String(), Topic: events.UserRegistered, Key: user.ID,
			Payload: &eventsv1.UserRegistered{
				EventId: eventID.String(), OccurredAt: timestamppb.New(user.CreatedAt),
				UserId: user.ID, Email: user.Email, FullName: user.FullName,
			},
		})
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation && pgErr.ConstraintName == emailConstraint {
		return domain.User{}, domain.ErrEmailTaken
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("create user: %w", err)
	}
	return user, nil
}

// ByEmail implements usecase.Users.
func (r *Users) ByEmail(ctx context.Context, email string) (domain.User, error) {
	return queryUser(ctx, r.db, `SELECT `+userColumns+` FROM users WHERE lower(email) = lower($1)`, email)
}

// ByID implements usecase.Users.
func (r *Users) ByID(ctx context.Context, id string) (domain.User, error) {
	return queryUser(ctx, r.db, `SELECT `+userColumns+` FROM users WHERE id = $1`, id)
}

// UpdatePasswordHash implements usecase.Users. It does nothing when the hash
// was changed in the meantime.
func (r *Users) UpdatePasswordHash(ctx context.Context, id, oldHash, newHash string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE users SET password_hash = $3, updated_at = now() WHERE id = $1 AND password_hash = $2`,
		id, oldHash, newHash)
	return err
}

// ChangeRole changes the role of an active user and records who did it. It
// returns domain.ErrNotFound unless the user currently has the role from.
func (r *Users) ChangeRole(ctx context.Context, id string, from, to domain.Role, operator string) error {
	// One statement, so there is never a change without a record.
	tag, err := r.db.Exec(ctx, `
		WITH changed AS (
			UPDATE users SET role = $3, updated_at = now()
			 WHERE id = $1 AND role = $2 AND status = 'active' RETURNING id)
		INSERT INTO role_changes (user_id, from_role, to_role, operator)
		SELECT id, $2, $3, $4 FROM changed`,
		id, from, to, operator)
	if err != nil {
		return fmt.Errorf("change role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}
