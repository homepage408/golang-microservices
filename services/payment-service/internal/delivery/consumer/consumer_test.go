package consumer

import (
	"context"
	"strings"
	"testing"

	"github.com/homepage408/golang-microservices/pkg/kafkax"
)

type fakePayments struct{ calls []string }

func (f *fakePayments) Confirmed(_ context.Context, payment, booking string) error {
	f.calls = append(f.calls, "confirmed "+payment+" "+booking)
	return nil
}

func (f *fakePayments) Rejected(_ context.Context, payment, booking string) error {
	f.calls = append(f.calls, "rejected "+payment+" "+booking)
	return nil
}

func TestHandlers(t *testing.T) {
	t.Parallel()
	const payment, booking = "01941f29-7c00-7000-8000-0000000000a1", "01941f29-7c00-7000-8000-0000000000b1"
	valid := `{"paymentId":"` + payment + `","bookingId":"` + booking + `"}`
	f := &fakePayments{}
	for want, handle := range map[string]kafkax.Handler{"confirmed": BookingConfirmed(f), "rejected": BookingPaymentRejected(f)} {
		f.calls = nil
		if err := handle(t.Context(), kafkax.Message{Value: []byte(valid)}); err != nil || len(f.calls) != 1 || f.calls[0] != want+" "+payment+" "+booking {
			t.Errorf("calls = %v, %v", f.calls, err)
		}
		for _, change := range [][2]string{{payment, ""}, {booking, "x"}, {"{", "["}} {
			if err := handle(t.Context(), kafkax.Message{Value: []byte(strings.Replace(valid, change[0], change[1], 1))}); err == nil || len(f.calls) != 1 {
				t.Errorf("%s: %v was accepted", want, change)
			}
		}
	}
}
