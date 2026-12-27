package http

import (
	"context"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

const (
	bookingsPath = "/api/v1/bookings"
	bookingID    = "01941f29-7c00-7000-8000-0000000000b1"
	bookingKey   = "kunci-0123456789"
	bookingBody  = `{"event_id":"` + eventID + `","items":[{"ticket_type_id":"` + userID + `","quantity":2}]}`
)

// fakeBooking remembers the last request.
type fakeBooking struct {
	bookingv1.BookingServiceClient
	got  proto.Message
	from grpcx.Identity
}

func (f *fakeBooking) answer(ctx context.Context, req proto.Message) *bookingv1.Booking {
	f.got, f.from = req, grpcx.IdentityFrom(ctx)
	return &bookingv1.Booking{
		Id: bookingID, EventId: eventID, EventTitle: "Konser", Status: bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED,
		TotalAmount: 500_000, Currency: "IDR", ExpiresAt: timestamppb.New(time.Date(2027, 1, 2, 10, 10, 0, 5, time.UTC)),
		Items:   []*bookingv1.BookingItem{{TicketTypeId: userID, Name: "Reguler", Quantity: 2, UnitPrice: 250_000}},
		Tickets: []*bookingv1.Ticket{{Id: eventID, TicketTypeId: userID, Code: "kode-tiket"}},
	}
}

func (f *fakeBooking) GetAvailability(ctx context.Context, req *bookingv1.GetAvailabilityRequest, _ ...grpc.CallOption) (*bookingv1.GetAvailabilityResponse, error) {
	f.answer(ctx, req)
	return &bookingv1.GetAvailabilityResponse{Items: []*bookingv1.GetAvailabilityResponse_Item{{TicketTypeId: userID}}}, nil
}

func (f *fakeBooking) CreateBooking(ctx context.Context, req *bookingv1.CreateBookingRequest, _ ...grpc.CallOption) (*bookingv1.CreateBookingResponse, error) {
	return &bookingv1.CreateBookingResponse{Booking: f.answer(ctx, req)}, nil
}

func (f *fakeBooking) ListBookings(ctx context.Context, req *bookingv1.ListBookingsRequest, _ ...grpc.CallOption) (*bookingv1.ListBookingsResponse, error) {
	return &bookingv1.ListBookingsResponse{Bookings: []*bookingv1.Booking{f.answer(ctx, req)}, NextCursor: "next"}, nil
}

func (f *fakeBooking) GetBooking(ctx context.Context, req *bookingv1.GetBookingRequest, _ ...grpc.CallOption) (*bookingv1.GetBookingResponse, error) {
	return &bookingv1.GetBookingResponse{Booking: f.answer(ctx, req)}, nil
}

func (f *fakeBooking) CancelBooking(ctx context.Context, req *bookingv1.CancelBookingRequest, _ ...grpc.CallOption) (*bookingv1.CancelBookingResponse, error) {
	return &bookingv1.CancelBookingResponse{Booking: f.answer(ctx, req)}, nil
}

func TestBookingRoutes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	headers := f.bearer(t, "user")
	headers[idempotencyKeyHeader] = bookingKey

	const (
		summary = `{"booking_id":"` + bookingID + `","event_id":"` + eventID + `","event_title":"Konser","status":"confirmed","total_amount":500000,` +
			`"currency":"IDR","expires_at":"2027-01-02T10:10:00Z","items":[{"ticket_type_id":"` + userID + `","name":"Reguler","quantity":2,"unit_price":250000}]`
		full = `{"data":` + summary + `,"tickets":[{"ticket_id":"` + eventID + `","ticket_type_id":"` + userID + `","code":"kode-tiket"}]}}`
	)
	for _, tt := range []struct {
		method, path, body string
		status             int
		want               string
		request            proto.Message
	}{
		{"POST", bookingsPath, bookingBody, 201, full, &bookingv1.CreateBookingRequest{
			EventId: eventID, IdempotencyKey: bookingKey, Items: []*bookingv1.CreateBookingRequest_Item{{TicketTypeId: userID, Quantity: 2}},
		}},
		{"GET", bookingsPath + "?limit=3&cursor=abc", "", 200, `{"data":{"bookings":[` + summary + `}],"next_cursor":"next"}}`, &bookingv1.ListBookingsRequest{Limit: 3, Cursor: "abc"}},
		{"GET", bookingsPath + "/" + bookingID, "", 200, full, &bookingv1.GetBookingRequest{BookingId: bookingID}},
		{"POST", bookingsPath + "/" + bookingID + "/cancel", "", 200, full, &bookingv1.CancelBookingRequest{BookingId: bookingID}},
	} {
		f.booking.got = nil
		requireError(t, f.send(t, tt.method, tt.path, tt.body, map[string]string{idempotencyKeyHeader: bookingKey}), apperror.InvalidAccessToken)
		if f.booking.got != nil {
			t.Errorf("%s %s reached the service without a token", tt.method, tt.path)
		}
		w := f.send(t, tt.method, tt.path, tt.body, headers)
		if w.Code != tt.status || w.Body.String() != tt.want {
			t.Errorf("%s %s: %d %s\nwant %s", tt.method, tt.path, w.Code, w.Body, tt.want)
		}
		if !proto.Equal(f.booking.got, tt.request) || f.booking.from.UserID != userID {
			t.Errorf("%s %s: request %v from %+v", tt.method, tt.path, f.booking.got, f.booking.from)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s may be cached", tt.method, tt.path)
		}
	}
	if strings.Contains(f.logs.String(), "kode-tiket") {
		t.Error("a ticket code was logged")
	}

	w := f.send(t, "GET", eventsPath+"/"+eventID+"/availability", "", nil)
	if want := `{"data":{"event_id":"` + eventID + `","ticket_types":[{"ticket_type_id":"` + userID + `","remaining":0}]}}`; w.Code != 200 || w.Body.String() != want {
		t.Errorf("availability: %d %s", w.Code, w.Body)
	}
}

func TestInvalidBookings(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	send := func(key, body string) errorBody {
		headers := maps.Clone(f.bearer(t, "user"))
		if key != "" {
			headers[idempotencyKeyHeader] = key
		}
		return requireError(t, f.send(t, http.MethodPost, bookingsPath, body, headers), apperror.ValidationFailed)
	}
	for _, key := range []string{"", bookingKey + "\xff"} {
		if got := send(key, bookingBody); len(got.Details) != 1 || got.Details[0].Field != idempotencyKeyHeader {
			t.Errorf("key %q: %v", key, got.Details)
		}
	}
	for name, body := range map[string]string{
		"price of an item": strings.Replace(bookingBody, `"quantity":2`, `"quantity":2,"price":1`, 1),
		"total":            strings.Replace(bookingBody, `{"event_id"`, `{"total_amount":1,"event_id"`, 1),
		"another user":     strings.Replace(bookingBody, `{"event_id"`, `{"user_id":"`+eventID+`","event_id"`, 1),
		"half a ticket":    strings.Replace(bookingBody, `"quantity":2`, `"quantity":0.5`, 1),
	} {
		if got := send(bookingKey, body); len(got.Details) != 1 || got.Details[0].Field != "body" {
			t.Errorf("%s: %v", name, got.Details)
		}
	}
	requireError(t, f.send(t, "GET", bookingsPath+"/x", "", f.bearer(t, "user")), apperror.NotFound)
	requireError(t, f.send(t, "GET", eventsPath+"/x/availability", "", nil), apperror.NotFound)
	if f.booking.got != nil {
		t.Errorf("a bad request reached the service: %v", f.booking.got)
	}
}
