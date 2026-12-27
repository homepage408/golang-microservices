// Package grpc exposes event-service to other services.
package grpc

import (
	"context"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/services/event-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/event-service/internal/usecase"
)

// AllowedCallers follows docs/pre-coding/06-security.md, section 1.
var AllowedCallers = grpcx.AllowedCallers{
	eventv1.EventService_ListEvents_FullMethodName:     {"gateway"},
	eventv1.EventService_GetEvent_FullMethodName:       {"gateway"},
	eventv1.EventService_ListMyEvents_FullMethodName:   {"gateway"},
	eventv1.EventService_CreateEvent_FullMethodName:    {"gateway"},
	eventv1.EventService_UpdateEvent_FullMethodName:    {"gateway"},
	eventv1.EventService_SetTicketTypes_FullMethodName: {"gateway"},
	eventv1.EventService_PublishEvent_FullMethodName:   {"gateway"},
}

// Server implements the RPCs of event-service.
type Server struct {
	eventv1.UnimplementedEventServiceServer
	events *usecase.Events
}

// NewServer returns the RPC handlers.
func NewServer(events *usecase.Events) *Server { return &Server{events: events} }

// ListEvents implements eventv1.EventServiceServer.
func (s *Server) ListEvents(ctx context.Context, req *eventv1.ListEventsRequest) (*eventv1.ListEventsResponse, error) {
	page, err := s.events.List(ctx, domain.Filter{
		Query: req.GetQuery(), City: req.GetCity(), From: toTime(req.GetFrom()),
	}, req.GetLimit(), req.GetCursor())
	if err != nil {
		return nil, err
	}
	return &eventv1.ListEventsResponse{Events: toProtos(page.Events), NextCursor: page.Next}, nil
}

// GetEvent implements eventv1.EventServiceServer.
func (s *Server) GetEvent(ctx context.Context, req *eventv1.GetEventRequest) (*eventv1.GetEventResponse, error) {
	id, err := eventID(req.GetEventId())
	if err != nil {
		return nil, err
	}
	e, err := s.events.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return &eventv1.GetEventResponse{Event: toProto(e)}, nil
}

// ListMyEvents implements eventv1.EventServiceServer.
func (s *Server) ListMyEvents(ctx context.Context, req *eventv1.ListMyEventsRequest) (*eventv1.ListMyEventsResponse, error) {
	organizer, err := organizerID(ctx)
	if err != nil {
		return nil, err
	}
	page, err := s.events.ListMine(ctx, organizer, req.GetLimit(), req.GetCursor())
	if err != nil {
		return nil, err
	}
	return &eventv1.ListMyEventsResponse{Events: toProtos(page.Events), NextCursor: page.Next}, nil
}

// CreateEvent implements eventv1.EventServiceServer.
func (s *Server) CreateEvent(ctx context.Context, req *eventv1.CreateEventRequest) (*eventv1.CreateEventResponse, error) {
	organizer, err := organizerID(ctx)
	if err != nil {
		return nil, err
	}
	e, err := s.events.Create(ctx, organizer, domain.Details{
		Title: req.GetTitle(), Description: req.GetDescription(), Venue: req.GetVenue(), City: req.GetCity(),
		StartsAt: toTime(req.GetStartsAt()), EndsAt: toTime(req.GetEndsAt()),
	})
	if err != nil {
		return nil, err
	}
	return &eventv1.CreateEventResponse{Event: toProto(e)}, nil
}

// UpdateEvent implements eventv1.EventServiceServer.
func (s *Server) UpdateEvent(ctx context.Context, req *eventv1.UpdateEventRequest) (*eventv1.UpdateEventResponse, error) {
	organizer, id, err := target(ctx, req.GetEventId())
	if err != nil {
		return nil, err
	}
	e, err := s.events.Update(ctx, id, organizer, domain.Change{
		Title: req.Title, Description: req.Description, Venue: req.Venue, City: req.City,
		StartsAt: toOptionalTime(req.GetStartsAt()), EndsAt: toOptionalTime(req.GetEndsAt()),
	})
	if err != nil {
		return nil, err
	}
	return &eventv1.UpdateEventResponse{Event: toProto(e)}, nil
}

// SetTicketTypes implements eventv1.EventServiceServer.
func (s *Server) SetTicketTypes(ctx context.Context, req *eventv1.SetTicketTypesRequest) (*eventv1.SetTicketTypesResponse, error) {
	organizer, id, err := target(ctx, req.GetEventId())
	if err != nil {
		return nil, err
	}
	types := make([]domain.TicketType, len(req.GetItems()))
	for i, item := range req.GetItems() {
		types[i] = domain.TicketType{
			Name: item.GetName(), PriceAmount: item.GetPriceAmount(), Quota: item.GetQuota(),
			SalesStartAt: toTime(item.GetSalesStartAt()), SalesEndAt: toTime(item.GetSalesEndAt()),
		}
	}
	e, err := s.events.SetTicketTypes(ctx, id, organizer, types)
	if err != nil {
		return nil, err
	}
	return &eventv1.SetTicketTypesResponse{Event: toProto(e)}, nil
}

// PublishEvent implements eventv1.EventServiceServer.
func (s *Server) PublishEvent(ctx context.Context, req *eventv1.PublishEventRequest) (*eventv1.PublishEventResponse, error) {
	organizer, id, err := target(ctx, req.GetEventId())
	if err != nil {
		return nil, err
	}
	e, err := s.events.Publish(ctx, id, organizer)
	if err != nil {
		return nil, err
	}
	return &eventv1.PublishEventResponse{Event: toProto(e)}, nil
}

// organizerID repeats the role check of the gateway, so that a mistake there
// does not open these RPCs.
func organizerID(ctx context.Context) (string, error) {
	identity := grpcx.IdentityFrom(ctx)
	id, err := uuid.Parse(identity.UserID)
	if err != nil {
		return "", apperror.New(apperror.InvalidAccessToken)
	}
	if identity.Role != domain.RoleOrganizer {
		return "", apperror.New(apperror.Forbidden)
	}
	return id.String(), nil
}

func target(ctx context.Context, id string) (organizer, event string, err error) {
	if organizer, err = organizerID(ctx); err != nil {
		return "", "", err
	}
	event, err = eventID(id)
	return organizer, event, err
}

// eventID returns the usual spelling. Anything else than a UUID cannot exist.
func eventID(id string) (string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", apperror.New(apperror.NotFound)
	}
	return parsed.String(), nil
}

// toTime returns the zero time for a missing or impossible timestamp, which the
// domain reports as missing.
func toTime(ts *timestamppb.Timestamp) time.Time {
	if ts == nil || !ts.IsValid() {
		return time.Time{}
	}
	return ts.AsTime()
}

func toOptionalTime(ts *timestamppb.Timestamp) *time.Time {
	if ts == nil {
		return nil
	}
	t := toTime(ts)
	return &t
}

func toProtos(events []domain.Event) []*eventv1.Event {
	result := make([]*eventv1.Event, len(events))
	for i, e := range events {
		result[i] = toProto(e)
	}
	return result
}

func toProto(e domain.Event) *eventv1.Event {
	status := eventv1.EventStatus_EVENT_STATUS_DRAFT
	if e.Status == domain.Published {
		status = eventv1.EventStatus_EVENT_STATUS_PUBLISHED
	}
	result := &eventv1.Event{
		Id: e.ID, Title: e.Title, Description: e.Description, Venue: e.Venue, City: e.City,
		StartsAt: timestamppb.New(e.StartsAt), EndsAt: timestamppb.New(e.EndsAt), Status: status,
	}
	for _, t := range e.TicketTypes {
		result.TicketTypes = append(result.TicketTypes, &eventv1.TicketType{
			Id: t.ID, Name: t.Name, PriceAmount: t.PriceAmount, Currency: t.Currency, Quota: t.Quota,
			SalesStartAt: timestamppb.New(t.SalesStartAt), SalesEndAt: timestamppb.New(t.SalesEndAt),
		})
	}
	return result
}
