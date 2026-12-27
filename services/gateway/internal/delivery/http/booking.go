package http

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
)

const idempotencyKeyHeader = "Idempotency-Key"

type bookingHandler struct {
	client bookingv1.BookingServiceClient
}

// createBookingRequest has no price: booking-service knows it.
type createBookingRequest struct {
	EventID string               `json:"event_id"`
	Items   []bookingItemRequest `json:"items"`
}

type bookingItemRequest struct {
	TicketTypeID string `json:"ticket_type_id"`
	Quantity     int32  `json:"quantity"`
}

type bookingResponse struct {
	BookingID   string                `json:"booking_id"`
	EventID     string                `json:"event_id"`
	EventTitle  string                `json:"event_title"`
	Status      string                `json:"status"`
	TotalAmount int64                 `json:"total_amount"`
	Currency    string                `json:"currency"`
	ExpiresAt   time.Time             `json:"expires_at"`
	Items       []bookingItemResponse `json:"items"`
	// Tickets is left out of lists.
	Tickets *[]ticketResponse `json:"tickets,omitempty"`
}

type bookingItemResponse struct {
	TicketTypeID string `json:"ticket_type_id"`
	Name         string `json:"name"`
	Quantity     int32  `json:"quantity"`
	UnitPrice    int64  `json:"unit_price"`
}

type ticketResponse struct {
	TicketID     string `json:"ticket_id"`
	TicketTypeID string `json:"ticket_type_id"`
	Code         string `json:"code"`
}

type bookingListResponse struct {
	Bookings   []bookingResponse `json:"bookings"`
	NextCursor string            `json:"next_cursor"`
}

type availabilityResponse struct {
	EventID     string                   `json:"event_id"`
	TicketTypes []ticketTypeAvailability `json:"ticket_types"`
}

type ticketTypeAvailability struct {
	TicketTypeID string `json:"ticket_type_id"`
	Remaining    int32  `json:"remaining"`
}

func (h bookingHandler) availability(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	resp, err := h.client.GetAvailability(c.Request.Context(), &bookingv1.GetAvailabilityRequest{EventId: id})
	if err != nil {
		writeError(c, err)
		return
	}
	result := availabilityResponse{EventID: id, TicketTypes: make([]ticketTypeAvailability, len(resp.GetItems()))}
	for i, item := range resp.GetItems() {
		result.TicketTypes[i] = ticketTypeAvailability{item.GetTicketTypeId(), item.GetRemaining()}
	}
	writeData(c, http.StatusOK, result)
}

func (h bookingHandler) create(c *gin.Context) {
	keys := c.Request.Header.Values(idempotencyKeyHeader)
	if len(keys) != 1 {
		writeError(c, apperror.Invalid(apperror.Field{Name: idempotencyKeyHeader, Reason: "required"}))
		return
	}
	// gRPC cannot carry broken UTF-8; the service checks the rest.
	for _, b := range []byte(keys[0]) {
		if b > '~' {
			writeError(c, apperror.Invalid(apperror.Field{Name: idempotencyKeyHeader, Reason: "16_to_100_visible_ascii_characters"}))
			return
		}
	}
	var req createBookingRequest
	if err := readJSON(c, &req); err != nil {
		writeError(c, err)
		return
	}
	items := make([]*bookingv1.CreateBookingRequest_Item, len(req.Items))
	for i, item := range req.Items {
		items[i] = &bookingv1.CreateBookingRequest_Item{TicketTypeId: item.TicketTypeID, Quantity: item.Quantity}
	}
	resp, err := h.client.CreateBooking(c.Request.Context(), &bookingv1.CreateBookingRequest{
		EventId: req.EventID, Items: items, IdempotencyKey: keys[0],
	})
	writeBooking(c, http.StatusCreated, resp, err)
}

func (h bookingHandler) list(c *gin.Context) {
	q := queryReader{c: c}
	req := &bookingv1.ListBookingsRequest{Limit: q.limit(), Cursor: q.text("cursor")}
	if err := q.err(); err != nil {
		writeError(c, err)
		return
	}
	resp, err := h.client.ListBookings(c.Request.Context(), req)
	if err != nil {
		writeError(c, err)
		return
	}
	list := bookingListResponse{Bookings: make([]bookingResponse, len(resp.GetBookings())), NextCursor: resp.GetNextCursor()}
	for i, b := range resp.GetBookings() {
		list.Bookings[i] = newBooking(b)
		list.Bookings[i].Tickets = nil
	}
	writeData(c, http.StatusOK, list)
}

func (h bookingHandler) get(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	resp, err := h.client.GetBooking(c.Request.Context(), &bookingv1.GetBookingRequest{BookingId: id})
	writeBooking(c, http.StatusOK, resp, err)
}

func (h bookingHandler) cancel(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	resp, err := h.client.CancelBooking(c.Request.Context(), &bookingv1.CancelBookingRequest{BookingId: id})
	writeBooking(c, http.StatusOK, resp, err)
}

func writeBooking(c *gin.Context, status int, resp interface{ GetBooking() *bookingv1.Booking }, err error) {
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, status, newBooking(resp.GetBooking()))
}

var bookingStatuses = map[bookingv1.BookingStatus]string{
	bookingv1.BookingStatus_BOOKING_STATUS_PENDING_PAYMENT: "pending_payment",
	bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED:       "confirmed",
	bookingv1.BookingStatus_BOOKING_STATUS_EXPIRED:         "expired",
	bookingv1.BookingStatus_BOOKING_STATUS_CANCELLED:       "cancelled",
}

func newBooking(b *bookingv1.Booking) bookingResponse {
	tickets := make([]ticketResponse, len(b.GetTickets()))
	for i, t := range b.GetTickets() {
		tickets[i] = ticketResponse{t.GetId(), t.GetTicketTypeId(), t.GetCode()}
	}
	result := bookingResponse{
		BookingID: b.GetId(), EventID: b.GetEventId(), EventTitle: b.GetEventTitle(), Status: bookingStatuses[b.GetStatus()],
		TotalAmount: b.GetTotalAmount(), Currency: b.GetCurrency(), ExpiresAt: b.GetExpiresAt().AsTime().Truncate(time.Second),
		Items: make([]bookingItemResponse, len(b.GetItems())), Tickets: &tickets,
	}
	for i, item := range b.GetItems() {
		result.Items[i] = bookingItemResponse{item.GetTicketTypeId(), item.GetName(), item.GetQuantity(), item.GetUnitPrice()}
	}
	return result
}
