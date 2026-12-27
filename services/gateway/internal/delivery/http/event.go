package http

import (
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
)

// eventHandler serves published events to everybody.
type eventHandler struct{ client eventv1.EventServiceClient }

type eventResponse struct {
	EventID string `json:"event_id"`
	Title   string `json:"title"`
	// Description is left out of the public list.
	Description *string              `json:"description,omitempty"`
	Venue       string               `json:"venue"`
	City        string               `json:"city"`
	StartsAt    time.Time            `json:"starts_at"`
	EndsAt      time.Time            `json:"ends_at"`
	Status      string               `json:"status"`
	TicketTypes []ticketTypeResponse `json:"ticket_types"`
}

type ticketTypeResponse struct {
	TicketTypeID string    `json:"ticket_type_id"`
	Name         string    `json:"name"`
	PriceAmount  int64     `json:"price_amount"`
	Currency     string    `json:"currency"`
	Quota        int32     `json:"quota"`
	SalesStartAt time.Time `json:"sales_start_at"`
	SalesEndAt   time.Time `json:"sales_end_at"`
}

type eventListResponse struct {
	Events     []eventResponse `json:"events"`
	NextCursor string          `json:"next_cursor"`
}

func (h eventHandler) list(c *gin.Context) {
	q := queryReader{c: c}
	req := &eventv1.ListEventsRequest{
		Query: q.text("q"), City: q.text("city"), From: q.time("from"), Limit: q.limit(), Cursor: q.text("cursor"),
	}
	if err := q.err(); err != nil {
		writeError(c, err)
		return
	}
	resp, err := h.client.ListEvents(c.Request.Context(), req)
	if err != nil {
		writeError(c, err)
		return
	}
	list := newEventList(resp.GetEvents(), resp.GetNextCursor())
	for i := range list.Events {
		list.Events[i].Description = nil
	}
	writeData(c, http.StatusOK, list)
}

func (h eventHandler) get(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	resp, err := h.client.GetEvent(c.Request.Context(), &eventv1.GetEventRequest{EventId: id})
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, http.StatusOK, newEvent(resp.GetEvent()))
}

// pathID answers with 404 when the ID in the path is not a UUID, because
// nothing can have that ID.
func pathID(c *gin.Context) (string, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperror.New(apperror.NotFound))
		return "", false
	}
	return id.String(), true
}

// queryReader reads query parameters and collects what is wrong with them.
type queryReader struct {
	c        *gin.Context
	problems []apperror.Field
}

func (q *queryReader) fail(name, reason string) {
	q.problems = append(q.problems, apperror.Field{Name: name, Reason: reason})
}

func (q *queryReader) err() error {
	if len(q.problems) == 0 {
		return nil
	}
	return apperror.Invalid(q.problems...)
}

// text rejects broken UTF-8, which gRPC cannot carry.
func (q *queryReader) text(name string) string {
	value := q.c.Query(name)
	if !utf8.ValidString(value) {
		q.fail(name, "malformed")
		return ""
	}
	return value
}

func (q *queryReader) time(name string) *timestamppb.Timestamp {
	value := q.c.Query(name)
	if value == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		q.fail(name, "rfc3339")
		return nil
	}
	return timestamppb.New(t)
}

// limit returns 0, which selects the default, when the parameter is missing.
func (q *queryReader) limit() int32 {
	value := q.c.Query("limit")
	if value == "" {
		return 0
	}
	n, err := strconv.ParseInt(value, 10, 32)
	switch {
	case err != nil:
		q.fail("limit", "number")
	case n < 1:
		q.fail("limit", "min")
	}
	return int32(n)
}

func newEventList(events []*eventv1.Event, next string) eventListResponse {
	list := eventListResponse{Events: make([]eventResponse, len(events)), NextCursor: next}
	for i, e := range events {
		list.Events[i] = newEvent(e)
	}
	return list
}

func newEvent(e *eventv1.Event) eventResponse {
	status := "draft"
	if e.GetStatus() == eventv1.EventStatus_EVENT_STATUS_PUBLISHED {
		status = "published"
	}
	description := e.GetDescription()
	result := eventResponse{
		EventID: e.GetId(), Title: e.GetTitle(), Description: &description, Venue: e.GetVenue(), City: e.GetCity(),
		StartsAt: e.GetStartsAt().AsTime(), EndsAt: e.GetEndsAt().AsTime(), Status: status,
		TicketTypes: make([]ticketTypeResponse, len(e.GetTicketTypes())),
	}
	for i, t := range e.GetTicketTypes() {
		result.TicketTypes[i] = ticketTypeResponse{
			TicketTypeID: t.GetId(), Name: t.GetName(), PriceAmount: t.GetPriceAmount(), Currency: t.GetCurrency(),
			Quota: t.GetQuota(), SalesStartAt: t.GetSalesStartAt().AsTime(), SalesEndAt: t.GetSalesEndAt().AsTime(),
		}
	}
	return result
}
