// Package requestid carries the ID that connects the log lines of one request
// across services.
package requestid

import (
	"context"

	"github.com/google/uuid"
)

const maxLength = 64

type contextKey struct{}

// Ensure returns id when it is safe to log, or a new ID otherwise.
func Ensure(id string) string {
	if valid(id) {
		return id
	}
	return uuid.Must(uuid.NewV7()).String()
}

// NewContext returns a context that carries id.
func NewContext(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// FromContext returns the ID, or an empty string when there is none.
func FromContext(ctx context.Context) string {
	id, _ := ctx.Value(contextKey{}).(string)
	return id
}

// valid keeps clients from smuggling fake content into logs.
func valid(id string) bool {
	if id == "" || len(id) > maxLength {
		return false
	}
	for _, c := range []byte(id) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}
