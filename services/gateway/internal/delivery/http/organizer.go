package http

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
)

// organizerHandler lets organizers manage their own events. event-service checks
// the owner.
type organizerHandler struct{ client eventv1.EventServiceClient }

type createEventRequest struct {
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Venue       string    `json:"venue"`
	City        string    `json:"city"`
	StartsAt    time.Time `json:"starts_at"`
	EndsAt      time.Time `json:"ends_at"`
}

// updateEventRequest only changes the fields that are present.
type updateEventRequest struct {
	Title       *string    `json:"title"`
	Description *string    `json:"description"`
	Venue       *string    `json:"venue"`
	City        *string    `json:"city"`
	StartsAt    *time.Time `json:"starts_at"`
	EndsAt      *time.Time `json:"ends_at"`
}

type ticketTypesRequest struct {
	TicketTypes []ticketTypeRequest `json:"ticket_types"`
}

type ticketTypeRequest struct {
	Name         string    `json:"name"`
	PriceAmount  int64     `json:"price_amount"`
	Quota        int32     `json:"quota"`
	SalesStartAt time.Time `json:"sales_start_at"`
	SalesEndAt   time.Time `json:"sales_end_at"`
}

func (h organizerHandler) list(c *gin.Context) {
	q := queryReader{c: c}
	req := &eventv1.ListMyEventsRequest{Limit: q.limit(), Cursor: q.text("cursor")}
	if err := q.err(); err != nil {
		writeError(c, err)
		return
	}
	resp, err := h.client.ListMyEvents(c.Request.Context(), req)
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, http.StatusOK, newEventList(resp.GetEvents(), resp.GetNextCursor()))
}

func (h organizerHandler) create(c *gin.Context) {
	var req createEventRequest
	if err := readJSON(c, &req); err != nil {
		writeError(c, err)
		return
	}
	resp, err := h.client.CreateEvent(c.Request.Context(), &eventv1.CreateEventRequest{
		Title: req.Title, Description: req.Description, Venue: req.Venue, City: req.City,
		StartsAt: timestamppb.New(req.StartsAt), EndsAt: timestamppb.New(req.EndsAt),
	})
	writeEvent(c, http.StatusCreated, resp, err)
}

func (h organizerHandler) update(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req updateEventRequest
	if err := readJSON(c, &req); err != nil {
		writeError(c, err)
		return
	}
	resp, err := h.client.UpdateEvent(c.Request.Context(), &eventv1.UpdateEventRequest{
		EventId: id, Title: req.Title, Description: req.Description, Venue: req.Venue, City: req.City,
		StartsAt: optionalTimestamp(req.StartsAt), EndsAt: optionalTimestamp(req.EndsAt),
	})
	writeEvent(c, http.StatusOK, resp, err)
}

func (h organizerHandler) setTicketTypes(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req ticketTypesRequest
	if err := readJSON(c, &req); err != nil {
		writeError(c, err)
		return
	}
	items := make([]*eventv1.SetTicketTypesRequest_Item, len(req.TicketTypes))
	for i, t := range req.TicketTypes {
		items[i] = &eventv1.SetTicketTypesRequest_Item{
			Name: t.Name, PriceAmount: t.PriceAmount, Quota: t.Quota,
			SalesStartAt: timestamppb.New(t.SalesStartAt), SalesEndAt: timestamppb.New(t.SalesEndAt),
		}
	}
	resp, err := h.client.SetTicketTypes(c.Request.Context(), &eventv1.SetTicketTypesRequest{EventId: id, Items: items})
	writeEvent(c, http.StatusOK, resp, err)
}

func (h organizerHandler) publish(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	resp, err := h.client.PublishEvent(c.Request.Context(), &eventv1.PublishEventRequest{EventId: id})
	writeEvent(c, http.StatusOK, resp, err)
}

func writeEvent(c *gin.Context, status int, resp interface{ GetEvent() *eventv1.Event }, err error) {
	if err != nil {
		writeError(c, err)
		return
	}
	writeData(c, status, newEvent(resp.GetEvent()))
}

func optionalTimestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}
