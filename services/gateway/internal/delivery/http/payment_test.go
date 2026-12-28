package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

const webhookPath = "/api/v1/webhooks/payments/fake"

type fakePayment struct {
	paymentv1.PaymentServiceClient
	booking string
	from    grpcx.Identity
	webhook *paymentv1.HandleWebhookRequest
	err     error
}

func (f *fakePayment) CreatePayment(ctx context.Context, req *paymentv1.CreatePaymentRequest, _ ...grpc.CallOption) (*paymentv1.CreatePaymentResponse, error) {
	f.booking, f.from = req.GetBookingId(), grpcx.IdentityFrom(ctx)
	return &paymentv1.CreatePaymentResponse{
		PaymentId: eventID, Status: paymentv1.PaymentStatus_PAYMENT_STATUS_PENDING, CheckoutUrl: "https://pay.example.com/x",
		ExpiresAt: timestamppb.New(time.Date(2027, 1, 2, 10, 10, 0, 5, time.UTC)),
	}, nil
}

func (f *fakePayment) HandleWebhook(_ context.Context, req *paymentv1.HandleWebhookRequest, _ ...grpc.CallOption) (*paymentv1.HandleWebhookResponse, error) {
	f.webhook = req
	return &paymentv1.HandleWebhookResponse{}, f.err
}

func TestCreatePayment(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	path := bookingsPath + "/" + bookingID + "/payments"
	requireError(t, f.send(t, "POST", path, "", nil), apperror.InvalidAccessToken)
	requireError(t, f.send(t, "POST", bookingsPath+"/x/payments", "", f.bearer(t, "user")), apperror.NotFound)
	if f.payment.booking != "" {
		t.Error("a bad request reached the service")
	}
	w := f.send(t, "POST", path, "", f.bearer(t, "user"))
	want := `{"data":{"payment_id":"` + eventID + `","status":"pending","checkout_url":"https://pay.example.com/x","expires_at":"2027-01-02T10:10:00Z"}}`
	if w.Code != 201 || w.Body.String() != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if f.payment.booking != bookingID || f.payment.from.UserID != userID {
		t.Errorf("request for %s from %+v", f.payment.booking, f.payment.from)
	}
}

func TestWebhook(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	headers := map[string]string{webhookTimestampHeader: "1800000000", webhookSignatureHeader: "abc123"}
	// Spaces, order and unknown fields are part of what was signed.
	body := "{ \"b\":1,\n \"a\": \"\xff\" , \"rahasia\":2}"

	w := f.send(t, "POST", webhookPath, body, headers)
	got := f.payment.webhook
	if w.Code != 200 || got == nil || string(got.GetRawBody()) != body || got.GetProvider() != "fake" || got.GetTimestamp() != "1800000000" || got.GetSignature() != "abc123" {
		t.Fatalf("%d %s, request %v", w.Code, w.Body, got)
	}
	if strings.Contains(f.logs.String(), "rahasia") {
		t.Error("the body was logged")
	}

	f.payment.webhook = nil
	for _, name := range []string{webhookTimestampHeader, webhookSignatureHeader} {
		for _, value := range []string{"", "a b", "\xff", strings.Repeat("a", 513)} {
			bad := map[string]string{webhookTimestampHeader: "1800000000", webhookSignatureHeader: "abc123"}
			bad[name] = value
			requireError(t, f.send(t, "POST", webhookPath, body, bad), apperror.InvalidSignature)
		}
	}
	requireError(t, f.send(t, "POST", "/api/v1/webhooks/payments/F%ff", body, headers), apperror.NotFound)
	requireError(t, f.send(t, "POST", webhookPath, strings.Repeat("a", maxBodyBytes+1), headers), apperror.ValidationFailed)
	if f.payment.webhook != nil {
		t.Error("a bad webhook reached the service")
	}
	f.payment.err = apperror.New(apperror.InvalidSignature)
	requireError(t, f.send(t, "POST", webhookPath, body, headers), apperror.InvalidSignature)
}
