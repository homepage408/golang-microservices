// Package repository stores the data of user-service.
package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/services/user-service/internal/domain"
)

// Profiles implements usecase.Repository.
type Profiles struct{ db *pgxpool.Pool }

// NewProfiles returns a repository that uses db.
func NewProfiles(db *pgxpool.Pool) *Profiles { return &Profiles{db} }

// ByID implements usecase.Repository.
func (r *Profiles) ByID(ctx context.Context, userID string) (domain.Profile, error) {
	var p domain.Profile
	err := r.db.QueryRow(ctx,
		`SELECT user_id, email, full_name, created_at FROM user_profiles WHERE user_id = $1`,
		userID).Scan(&p.UserID, &p.Email, &p.FullName, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Profile{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Profile{}, fmt.Errorf("query profile: %w", err)
	}
	return p, nil
}

// Add implements usecase.Repository.
func (r *Profiles) Add(ctx context.Context, p domain.Profile) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_profiles (user_id, email, full_name, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO NOTHING`,
		p.UserID, p.Email, p.FullName, p.CreatedAt)
	if err != nil {
		return fmt.Errorf("add profile: %w", err)
	}
	return nil
}
