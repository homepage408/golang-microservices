package grpc

import (
	"context"
	"testing"

	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// The server has no use cases, so a call that passes the check would panic.
func TestOrganizerRPCsCheckTheRole(t *testing.T) {
	t.Parallel()
	const id = "01941f29-7c00-7000-8000-000000000001"
	s := NewServer(nil)
	calls := map[string]func(context.Context) error{
		"ListMyEvents": func(ctx context.Context) error { _, err := s.ListMyEvents(ctx, nil); return err },
		"CreateEvent":  func(ctx context.Context) error { _, err := s.CreateEvent(ctx, nil); return err },
		"UpdateEvent": func(ctx context.Context) error {
			_, err := s.UpdateEvent(ctx, &eventv1.UpdateEventRequest{EventId: id})
			return err
		},
		"SetTicketTypes": func(ctx context.Context) error { _, err := s.SetTicketTypes(ctx, nil); return err },
		"PublishEvent":   func(ctx context.Context) error { _, err := s.PublishEvent(ctx, nil); return err },
	}
	for name, call := range calls {
		for _, tt := range []struct {
			identity grpcx.Identity
			want     apperror.Code
		}{
			{grpcx.Identity{}, apperror.InvalidAccessToken},
			{grpcx.Identity{Role: "organizer"}, apperror.InvalidAccessToken},
			{grpcx.Identity{UserID: "x", Role: "organizer"}, apperror.InvalidAccessToken},
			{grpcx.Identity{UserID: id}, apperror.Forbidden},
			{grpcx.Identity{UserID: id, Role: "user"}, apperror.Forbidden},
			{grpcx.Identity{UserID: id, Role: "admin"}, apperror.Forbidden},
		} {
			if err := call(grpcx.WithIdentity(t.Context(), tt.identity)); apperror.From(err).Code != tt.want {
				t.Errorf("%s as %+v: %v, want %s", name, tt.identity, err, tt.want)
			}
		}
	}

	organizer := grpcx.WithIdentity(t.Context(), grpcx.Identity{UserID: id, Role: "organizer"})
	if _, err := s.PublishEvent(organizer, &eventv1.PublishEventRequest{EventId: "x"}); apperror.From(err).Code != apperror.NotFound {
		t.Errorf("publish with a malformed ID: %v", err)
	}
	if _, err := s.GetEvent(t.Context(), &eventv1.GetEventRequest{EventId: "' OR 1=1"}); apperror.From(err).Code != apperror.NotFound {
		t.Errorf("get with a malformed ID: %v", err)
	}
}
