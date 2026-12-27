// Package grpc exposes booking-service to other services.
package grpc

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/usecase"
)

// AllowedCallers follows docs/pre-coding/06-security.md, section 1.
var AllowedCallers = grpcx.AllowedCallers{
	bookingv1.BookingService_GetAvailability_FullMethodName:   {"gateway"},
	bookingv1.BookingService_CreateBooking_FullMethodName:     {"gateway"},
	bookingv1.BookingService_ListBookings_FullMethodName:      {"gateway"},
	bookingv1.BookingService_GetBooking_FullMethodName:        {"gateway"},
	bookingv1.BookingService_CancelBooking_FullMethodName:     {"gateway"},
	bookingv1.BookingService_GetPayableBooking_FullMethodName: {"payment-service"},
}

// Server implements the RPCs of booking-service.
type Server struct {
	bookingv1.UnimplementedBookingServiceServer
	bookings *usecase.Bookings
}

// NewServer returns the RPC handlers.
func NewServer(bookings *usecase.Bookings) *Server { return &Server{bookings: bookings} }

// GetAvailability implements bookingv1.BookingServiceServer.
func (s *Server) GetAvailability(ctx context.Context, req *bookingv1.GetAvailabilityRequest) (*bookingv1.GetAvailabilityResponse, error) {
	eventID, err := parseID(req.GetEventId())
	if err != nil {
		return nil, err
	}
	items, err := s.bookings.Availability(ctx, eventID)
	if err != nil {
		return nil, err
	}
	resp := &bookingv1.GetAvailabilityResponse{}
	for _, item := range items {
		resp.Items = append(resp.Items, &bookingv1.GetAvailabilityResponse_Item{TicketTypeId: item.TicketTypeID, Remaining: item.Remaining})
	}
	return resp, nil
}

// CreateBooking implements bookingv1.BookingServiceServer.
func (s *Server) CreateBooking(ctx context.Context, req *bookingv1.CreateBookingRequest) (*bookingv1.CreateBookingResponse, error) {
	user, err := userID(ctx)
	if err != nil {
		return nil, err
	}
	wishes := make([]domain.Wish, len(req.GetItems()))
	for i, item := range req.GetItems() {
		wishes[i] = domain.Wish{TicketTypeID: item.GetTicketTypeId(), Quantity: item.GetQuantity()}
	}
	b, err := s.bookings.Create(ctx, user, req.GetEventId(), req.GetIdempotencyKey(), wishes)
	if err != nil {
		return nil, err
	}
	return &bookingv1.CreateBookingResponse{Booking: toProto(b)}, nil
}

// ListBookings implements bookingv1.BookingServiceServer.
func (s *Server) ListBookings(ctx context.Context, req *bookingv1.ListBookingsRequest) (*bookingv1.ListBookingsResponse, error) {
	user, err := userID(ctx)
	if err != nil {
		return nil, err
	}
	bookings, next, err := s.bookings.List(ctx, user, req.GetLimit(), req.GetCursor())
	if err != nil {
		return nil, err
	}
	resp := &bookingv1.ListBookingsResponse{NextCursor: next}
	for _, b := range bookings {
		resp.Bookings = append(resp.Bookings, toProto(b))
	}
	return resp, nil
}

// GetBooking implements bookingv1.BookingServiceServer.
func (s *Server) GetBooking(ctx context.Context, req *bookingv1.GetBookingRequest) (*bookingv1.GetBookingResponse, error) {
	user, id, err := target(ctx, req.GetBookingId())
	if err != nil {
		return nil, err
	}
	b, err := s.bookings.Get(ctx, id, user)
	if err != nil {
		return nil, err
	}
	return &bookingv1.GetBookingResponse{Booking: toProto(b)}, nil
}

// CancelBooking implements bookingv1.BookingServiceServer.
func (s *Server) CancelBooking(ctx context.Context, req *bookingv1.CancelBookingRequest) (*bookingv1.CancelBookingResponse, error) {
	user, id, err := target(ctx, req.GetBookingId())
	if err != nil {
		return nil, err
	}
	b, err := s.bookings.Cancel(ctx, id, user)
	if err != nil {
		return nil, err
	}
	return &bookingv1.CancelBookingResponse{Booking: toProto(b)}, nil
}

// GetPayableBooking implements bookingv1.BookingServiceServer.
func (s *Server) GetPayableBooking(ctx context.Context, req *bookingv1.GetPayableBookingRequest) (*bookingv1.GetPayableBookingResponse, error) {
	user, id, err := target(ctx, req.GetBookingId())
	if err != nil {
		return nil, err
	}
	b, err := s.bookings.Payable(ctx, id, user)
	if err != nil {
		return nil, err
	}
	return &bookingv1.GetPayableBookingResponse{
		BookingId: b.ID, Amount: b.TotalAmount, Currency: b.Currency, ExpiresAt: timestamppb.New(b.ExpiresAt),
	}, nil
}

func userID(ctx context.Context) (string, error) {
	id, err := uuid.Parse(grpcx.IdentityFrom(ctx).UserID)
	if err != nil {
		return "", apperror.New(apperror.InvalidAccessToken)
	}
	return id.String(), nil
}

func target(ctx context.Context, bookingID string) (user, id string, err error) {
	if user, err = userID(ctx); err != nil {
		return "", "", err
	}
	id, err = parseID(bookingID)
	return user, id, err
}

// parseID returns the usual spelling. Anything else than a UUID cannot exist.
func parseID(id string) (string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", apperror.New(apperror.NotFound)
	}
	return parsed.String(), nil
}

var statuses = map[domain.Status]bookingv1.BookingStatus{
	domain.Pending:   bookingv1.BookingStatus_BOOKING_STATUS_PENDING_PAYMENT,
	domain.Confirmed: bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED,
	domain.Expired:   bookingv1.BookingStatus_BOOKING_STATUS_EXPIRED,
	domain.Cancelled: bookingv1.BookingStatus_BOOKING_STATUS_CANCELLED,
}

func toProto(b domain.Booking) *bookingv1.Booking {
	result := &bookingv1.Booking{
		Id: b.ID, EventId: b.EventID, EventTitle: b.EventTitle, Status: statuses[b.Status],
		TotalAmount: b.TotalAmount, Currency: b.Currency, ExpiresAt: timestamppb.New(b.ExpiresAt),
	}
	for _, item := range b.Items {
		result.Items = append(result.Items, &bookingv1.BookingItem{
			TicketTypeId: item.TicketTypeID, Name: item.Name, Quantity: item.Quantity, UnitPrice: item.UnitPrice,
		})
	}
	for _, t := range b.Tickets {
		result.Tickets = append(result.Tickets, &bookingv1.Ticket{Id: t.ID, TicketTypeId: t.TicketTypeID, Code: t.Code})
	}
	return result
}
