// Package consumer handles the events that user-service listens to.
package consumer

import (
	"context"
	"unicode/utf8"

	"github.com/google/uuid"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/services/user-service/internal/domain"
)

const maxNameLength = 100

// Profiles stores the profile of a new user. Doing it twice must be harmless.
type Profiles interface {
	Add(ctx context.Context, p domain.Profile) error
}

// UserRegistered creates the profile of a new user.
func UserRegistered(profiles Profiles) kafkax.Handler {
	return func(ctx context.Context, m kafkax.Message) error {
		var e eventsv1.UserRegistered
		if err := kafkax.Decode(m, &e); err != nil {
			return err
		}
		switch {
		case uuid.Validate(e.GetUserId()) != nil:
			return kafkax.Permanent("user_id is not a UUID")
		case e.GetEmail() == "":
			return kafkax.Permanent("email is missing")
		case e.GetFullName() == "" || utf8.RuneCountInString(e.GetFullName()) > maxNameLength:
			return kafkax.Permanent("full_name is missing or too long")
		case e.GetOccurredAt() == nil || !e.GetOccurredAt().IsValid():
			return kafkax.Permanent("occurred_at is missing or not valid")
		}
		return profiles.Add(ctx, domain.Profile{
			UserID: e.GetUserId(), Email: e.GetEmail(), FullName: e.GetFullName(),
			CreatedAt: e.GetOccurredAt().AsTime(),
		})
	}
}
