// Package client connects the gateway to the services behind it.
package client

import (
	"time"

	"google.golang.org/grpc"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

// NewAuth connects to auth-service.
func NewAuth(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "auth-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			authv1.AuthService_Register_FullMethodName: {Timeout: 5 * time.Second},
			authv1.AuthService_Login_FullMethodName:    {Timeout: 5 * time.Second},
			// Never retry: a second attempt with the same token counts as theft
			// and ends the session.
			authv1.AuthService_Refresh_FullMethodName: {Timeout: 3 * time.Second},
			authv1.AuthService_Logout_FullMethodName:  {Timeout: 3 * time.Second},
		},
	})
}

// NewEvent connects to event-service.
func NewEvent(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	read := grpcx.CallPolicy{Timeout: 2 * time.Second, Retry: true}
	write := grpcx.CallPolicy{Timeout: 3 * time.Second}
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "event-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			eventv1.EventService_ListEvents_FullMethodName:     read,
			eventv1.EventService_GetEvent_FullMethodName:       read,
			eventv1.EventService_ListMyEvents_FullMethodName:   read,
			eventv1.EventService_CreateEvent_FullMethodName:    write,
			eventv1.EventService_UpdateEvent_FullMethodName:    write,
			eventv1.EventService_SetTicketTypes_FullMethodName: write,
			eventv1.EventService_PublishEvent_FullMethodName:   write,
		},
	})
}

// NewBooking connects to booking-service.
func NewBooking(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	read := grpcx.CallPolicy{Timeout: 2 * time.Second, Retry: true}
	// Buyers of a popular event wait for each other.
	write := grpcx.CallPolicy{Timeout: 5 * time.Second}
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "booking-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			bookingv1.BookingService_GetAvailability_FullMethodName: read,
			bookingv1.BookingService_ListBookings_FullMethodName:    read,
			bookingv1.BookingService_GetBooking_FullMethodName:      read,
			bookingv1.BookingService_CreateBooking_FullMethodName:   write,
			bookingv1.BookingService_CancelBooking_FullMethodName:   write,
		},
	})
}

// NewPayment connects to payment-service. Nothing is retried: the provider
// repeats its webhooks itself.
func NewPayment(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "payment-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			// Waits for the payment provider.
			paymentv1.PaymentService_CreatePayment_FullMethodName: {Timeout: 10 * time.Second},
			paymentv1.PaymentService_HandleWebhook_FullMethodName: {Timeout: 5 * time.Second},
		},
	})
}

// NewUser connects to user-service.
func NewUser(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "user-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			userv1.UserService_GetMe_FullMethodName: {Timeout: 2 * time.Second, Retry: true},
		},
	})
}
