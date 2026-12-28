// Package bookingclient reads bookings from booking-service.
package bookingclient

import (
	"context"
	"time"

	"google.golang.org/grpc"

	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/usecase"
)

// Dial connects to booking-service.
func Dial(addr string, tls grpcx.TLSConfig) (*grpc.ClientConn, error) {
	return grpcx.Dial(grpcx.ClientOptions{
		Addr: addr, Service: "booking-service", TLS: tls,
		Policies: map[string]grpcx.CallPolicy{
			bookingv1.BookingService_GetPayableBooking_FullMethodName: {Timeout: 2 * time.Second, Retry: true},
		},
	})
}

// Bookings implements usecase.Bookings.
type Bookings struct {
	client bookingv1.BookingServiceClient
}

// New returns a reader that uses conn.
func New(conn grpc.ClientConnInterface) *Bookings {
	return &Bookings{bookingv1.NewBookingServiceClient(conn)}
}

// Payable implements usecase.Bookings. The user travels with ctx, and
// booking-service checks that the booking belongs to them.
func (b *Bookings) Payable(ctx context.Context, bookingID string) (usecase.Payable, error) {
	resp, err := b.client.GetPayableBooking(ctx, &bookingv1.GetPayableBookingRequest{BookingId: bookingID})
	if err != nil {
		return usecase.Payable{}, err
	}
	return usecase.Payable{Amount: resp.GetAmount(), Currency: resp.GetCurrency(), ExpiresAt: resp.GetExpiresAt().AsTime()}, nil
}
