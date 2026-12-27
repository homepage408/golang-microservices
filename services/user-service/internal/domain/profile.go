// Package domain holds the entities of user-service.
package domain

import (
	"errors"
	"time"
)

// ErrNotFound is returned when a profile or account does not exist.
var ErrNotFound = errors.New("not found")

// Profile is the public data of a user.
type Profile struct {
	UserID    string
	Email     string
	FullName  string
	CreatedAt time.Time
}
