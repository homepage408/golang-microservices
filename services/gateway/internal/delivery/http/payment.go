package http

import (
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"

	paymentv1 "github.com/homepage408/golang-microservices/gen/payment/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
)

const (
	webhookTimestampHeader = "X-Webhook-Timestamp"
	webhookSignatureHeader = "X-Webhook-Signature"
)

// These values are passed on, and gRPC cannot carry every byte.
var (
	providerName  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	webhookHeader = regexp.MustCompile(`^[!-~]{1,512}$`)
)

type paymentHandler struct {
	client paymentv1.PaymentServiceClient
}

type paymentResponse struct {
	PaymentID   string    `json:"payment_id"`
	Status      string    `json:"status"`
	CheckoutURL string    `json:"checkout_url"`
	ExpiresAt   time.Time `json:"expires_at"`
}

var paymentStatuses = map[paymentv1.PaymentStatus]string{
	paymentv1.PaymentStatus_PAYMENT_STATUS_PENDING:         "pending",
	paymentv1.PaymentStatus_PAYMENT_STATUS_SUCCEEDED:       "succeeded",
	paymentv1.PaymentStatus_PAYMENT_STATUS_FAILED:          "failed",
	paymentv1.PaymentStatus_PAYMENT_STATUS_EXPIRED:         "expired",
	paymentv1.PaymentStatus_PAYMENT_STATUS_REFUND_PENDING:  "refund_pending",
	paymentv1.PaymentStatus_PAYMENT_STATUS_REFUNDED:        "refunded",
	paymentv1.PaymentStatus_PAYMENT_STATUS_REVIEW_REQUIRED: "review_required",
}

func (h paymentHandler) create(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	resp, err := h.client.CreatePayment(c.Request.Context(), &paymentv1.CreatePaymentRequest{BookingId: id})
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, http.StatusCreated, paymentResponse{
		resp.GetPaymentId(), paymentStatuses[resp.GetStatus()], resp.GetCheckoutUrl(), resp.GetExpiresAt().AsTime().Truncate(time.Second),
	})
}

// webhook passes on the body byte for byte: payment-service checks the
// signature, and the gateway does not know the secret.
func (h paymentHandler) webhook(c *gin.Context) {
	provider := c.Param("provider")
	if !providerName.MatchString(provider) {
		writeError(c, apperror.New(apperror.NotFound))
		return
	}
	timestamps, signatures := c.Request.Header.Values(webhookTimestampHeader), c.Request.Header.Values(webhookSignatureHeader)
	if len(timestamps) != 1 || len(signatures) != 1 || !webhookHeader.MatchString(timestamps[0]) || !webhookHeader.MatchString(signatures[0]) {
		writeError(c, apperror.New(apperror.InvalidSignature))
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		writeError(c, invalidBody(err))
		return
	}
	_, err = h.client.HandleWebhook(c.Request.Context(), &paymentv1.HandleWebhookRequest{
		Provider: provider, Timestamp: timestamps[0], Signature: signatures[0], RawBody: body,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, http.StatusOK, gin.H{"received": true})
}
