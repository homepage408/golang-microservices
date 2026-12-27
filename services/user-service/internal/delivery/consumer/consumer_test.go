package consumer

import (
	"context"
	"strings"
	"testing"

	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/services/user-service/internal/domain"
)

type recorder struct{ added []domain.Profile }

func (r *recorder) Add(_ context.Context, p domain.Profile) error {
	r.added = append(r.added, p)
	return nil
}

func TestUserRegisteredChecksThePayload(t *testing.T) {
	t.Parallel()
	const valid = `{"eventId":"e","occurredAt":"2026-12-27T10:00:00Z","userId":"01941f29-7c00-7000-8000-000000000001","email":"budi@example.com","fullName":"Budi"}`
	r := &recorder{}
	handle := UserRegistered(r)
	if err := handle(t.Context(), kafkax.Message{Value: []byte(valid)}); err != nil || len(r.added) != 1 || r.added[0].FullName != "Budi" {
		t.Fatalf("valid event: %v, %+v", err, r.added)
	}
	for name, payload := range map[string]string{
		"not JSON":     `{`,
		"empty object": `{}`,
		"user_id":      strings.Replace(valid, "01941f29", "x", 1),
		"email":        strings.Replace(valid, "budi@example.com", "", 1),
		"full_name":    strings.Replace(valid, `"Budi"`, `"`+strings.Repeat("é", 101)+`"`, 1),
		"occurred_at":  strings.Replace(valid, `"occurredAt":"2026-12-27T10:00:00Z",`, "", 1),
	} {
		if err := handle(t.Context(), kafkax.Message{Value: []byte(payload)}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(r.added) != 1 {
		t.Errorf("stored %d profiles, want 1", len(r.added))
	}
}
