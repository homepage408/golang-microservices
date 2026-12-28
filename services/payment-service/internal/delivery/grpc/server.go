// Package grpc exposes payment-service to other services.
package grpc

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/usecase"
)

// AllowedCallers follows docs/pre-coding/06-security.md, section 1.
var AllowedCallers = grpcx.AllowedCallers{
	paymentv1.PaymentService_CreatePayment_FullMethodName: {"gateway"},
	paymentv1.PaymentService_HandleWebhook_FullMethodName: {"gateway"},
}

// Server implements the RPCs of payment-service.
type Server struct {
	paymentv1.UnimplementedPaymentServiceServer
	payments *usecase.Payments
}

// NewServer returns the RPC handlers.
func NewServer(payments *usecase.Payments) *Server { return &Server{payments: payments} }

// CreatePayment implements paymentv1.PaymentServiceServer.
func (s *Server) CreatePayment(ctx context.Context, req *paymentv1.CreatePaymentRequest) (*paymentv1.CreatePaymentResponse, error) {
	user, err := uuid.Parse(grpcx.IdentityFrom(ctx).UserID)
	if err != nil {
		return nil, apperror.New(apperror.InvalidAccessToken)
	}
	booking, err := uuid.Parse(req.GetBookingId())
	if err != nil {
		return nil, apperror.New(apperror.NotFound)
	}
	p, err := s.payments.Create(ctx, user.String(), booking.String())
	if err != nil {
		return nil, err
	}
	return &paymentv1.CreatePaymentResponse{
		PaymentId: p.ID, Status: statuses[p.Status], CheckoutUrl: p.CheckoutURL, ExpiresAt: timestamppb.New(p.ExpiresAt),
	}, nil
}

// HandleWebhook implements paymentv1.PaymentServiceServer.
func (s *Server) HandleWebhook(ctx context.Context, req *paymentv1.HandleWebhookRequest) (*paymentv1.HandleWebhookResponse, error) {
	if err := s.payments.Webhook(ctx, req.GetProvider(), req.GetTimestamp(), req.GetSignature(), req.GetRawBody()); err != nil {
		return nil, err
	}
	return &paymentv1.HandleWebhookResponse{}, nil
}

var statuses = map[domain.Status]paymentv1.PaymentStatus{
	domain.Pending:        paymentv1.PaymentStatus_PAYMENT_STATUS_PENDING,
	domain.Succeeded:      paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED,
	domain.Failed:         paymentv1.PaymentStatus_PAYMENT_STATUS_FAILED,
	domain.Expired:        paymentv1.PaymentStatus_PAYMENT_STATUS_EXPIRED,
	domain.RefundPending:  paymentv1.PaymentStatus_PAYMENT_STATUS_REFUND_PENDING,
	domain.Refunded:       paymentv1.PaymentStatus_PAYMENT_STATUS_REFUNDED,
	domain.ReviewRequired: paymentv1.PaymentStatus_PAYMENT_STATUS_REVIEW_REQUIRED,
}
