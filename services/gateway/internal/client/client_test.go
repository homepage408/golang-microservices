package client

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// startUnavailable answers every RPC with UNAVAILABLE and counts the attempts.
func startUnavailable(t *testing.T) (addr string, attempts *atomic.Int32) {
	t.Helper()
	attempts = &atomic.Int32{}
	server := grpc.NewServer(grpc.UnaryInterceptor(
		func(context.Context, any, *grpc.UnaryServerInfo, grpc.UnaryHandler) (any, error) {
			attempts.Add(1)
			return nil, status.Error(codes.Unavailable, "restarting")
		}))
	authv1.RegisterAuthServiceServer(server, authv1.UnimplementedAuthServiceServer{})
	userv1.RegisterUserServiceServer(server, userv1.UnimplementedUserServiceServer{})
	eventv1.RegisterEventServiceServer(server, eventv1.UnimplementedEventServiceServer{})
	bookingv1.RegisterBookingServiceServer(server, bookingv1.UnimplementedBookingServiceServer{})
	paymentv1.RegisterPaymentServiceServer(server, paymentv1.UnimplementedPaymentServiceServer{})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	return lis.Addr().String(), attempts
}

func TestOnlyReadsAreRetried(t *testing.T) {
	t.Parallel()
	addr, attempts := startUnavailable(t)
	authConn, err := NewAuth(addr, grpcx.TLSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = authConn.Close() })
	userConn, err := NewUser(addr, grpcx.TLSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = userConn.Close() })
	eventConn, err := NewEvent(addr, grpcx.TLSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eventConn.Close() })
	auth, user := authv1.NewAuthServiceClient(authConn), userv1.NewUserServiceClient(userConn)
	event := eventv1.NewEventServiceClient(eventConn)
	bookingConn, err := NewBooking(addr, grpcx.TLSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bookingConn.Close() })
	booking := bookingv1.NewBookingServiceClient(bookingConn)
	paymentConn, err := NewPayment(addr, grpcx.TLSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = paymentConn.Close() })
	payment := paymentv1.NewPaymentServiceClient(paymentConn)

	ctx := t.Context()
	for _, tt := range []struct {
		name string
		call func() error
		want int32
	}{
		{"Refresh", func() error { _, err := auth.Refresh(ctx, &authv1.RefreshRequest{}); return err }, 1},
		{"Login", func() error { _, err := auth.Login(ctx, &authv1.LoginRequest{}); return err }, 1},
		{"Register", func() error { _, err := auth.Register(ctx, &authv1.RegisterRequest{}); return err }, 1},
		{"Logout", func() error { _, err := auth.Logout(ctx, &authv1.LogoutRequest{}); return err }, 1},
		{"GetMe", func() error { _, err := user.GetMe(ctx, &userv1.GetMeRequest{}); return err }, 3},
		{"ListEvents", func() error { _, err := event.ListEvents(ctx, &eventv1.ListEventsRequest{}); return err }, 3},
		{"GetEvent", func() error { _, err := event.GetEvent(ctx, &eventv1.GetEventRequest{}); return err }, 3},
		{"ListMyEvents", func() error { _, err := event.ListMyEvents(ctx, &eventv1.ListMyEventsRequest{}); return err }, 3},
		{"CreateEvent", func() error { _, err := event.CreateEvent(ctx, &eventv1.CreateEventRequest{}); return err }, 1},
		{"UpdateEvent", func() error { _, err := event.UpdateEvent(ctx, &eventv1.UpdateEventRequest{}); return err }, 1},
		{"SetTicketTypes", func() error { _, err := event.SetTicketTypes(ctx, &eventv1.SetTicketTypesRequest{}); return err }, 1},
		{"PublishEvent", func() error { _, err := event.PublishEvent(ctx, &eventv1.PublishEventRequest{}); return err }, 1},
		{"GetAvailability", func() error { _, err := booking.GetAvailability(ctx, &bookingv1.GetAvailabilityRequest{}); return err }, 3},
		{"ListBookings", func() error { _, err := booking.ListBookings(ctx, &bookingv1.ListBookingsRequest{}); return err }, 3},
		{"GetBooking", func() error { _, err := booking.GetBooking(ctx, &bookingv1.GetBookingRequest{}); return err }, 3},
		{"CreateBooking", func() error { _, err := booking.CreateBooking(ctx, &bookingv1.CreateBookingRequest{}); return err }, 1},
		{"CancelBooking", func() error { _, err := booking.CancelBooking(ctx, &bookingv1.CancelBookingRequest{}); return err }, 1},
		{"CreatePayment", func() error { _, err := payment.CreatePayment(ctx, &paymentv1.CreatePaymentRequest{}); return err }, 1},
		{"HandleWebhook", func() error { _, err := payment.HandleWebhook(ctx, &paymentv1.HandleWebhookRequest{}); return err }, 1},
	} {
		attempts.Store(0)
		if got := apperror.From(tt.call()).Code; got != apperror.ServiceUnavailable {
			t.Errorf("%s: code = %s, want %s", tt.name, got, apperror.ServiceUnavailable)
		}
		if got := attempts.Load(); got != tt.want {
			t.Errorf("%s was sent %d times, want %d", tt.name, got, tt.want)
		}
	}
}
