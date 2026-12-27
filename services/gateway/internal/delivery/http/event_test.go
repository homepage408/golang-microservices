package http

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventv1 "github.com/homepage408/golang-microservices/gen/event/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
)

const (
	eventsPath    = "/api/v1/events"
	organizerPath = "/api/v1/organizer/events"
	eventID       = "01941f29-7c00-7000-8000-0000000000e1"
)

// fakeEvent remembers the last request.
type fakeEvent struct {
	eventv1.EventServiceClient
	got  proto.Message
	from grpcx.Identity
}

func (f *fakeEvent) answer(ctx context.Context, req proto.Message) *eventv1.Event {
	f.got, f.from = req, grpcx.IdentityFrom(ctx)
	at := func(hour int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(2027, 1, 2, hour, 0, 0, 0, time.UTC))
	}
	return &eventv1.Event{
		Id: eventID, Title: "Konser", Description: "Keterangan", Venue: "Sabuga", City: "Bandung",
		StartsAt: at(19), EndsAt: at(21), Status: eventv1.EventStatus_EVENT_STATUS_PUBLISHED,
		TicketTypes: []*eventv1.TicketType{{
			Id: userID, Name: "Reguler", PriceAmount: 250_000, Currency: "IDR", Quota: 100, SalesStartAt: at(1), SalesEndAt: at(18),
		}},
	}
}

func (f *fakeEvent) ListEvents(ctx context.Context, req *eventv1.ListEventsRequest, _ ...grpc.CallOption) (*eventv1.ListEventsResponse, error) {
	return &eventv1.ListEventsResponse{Events: []*eventv1.Event{f.answer(ctx, req)}, NextCursor: "next"}, nil
}

func (f *fakeEvent) GetEvent(ctx context.Context, req *eventv1.GetEventRequest, _ ...grpc.CallOption) (*eventv1.GetEventResponse, error) {
	return &eventv1.GetEventResponse{Event: f.answer(ctx, req)}, nil
}

func (f *fakeEvent) ListMyEvents(ctx context.Context, req *eventv1.ListMyEventsRequest, _ ...grpc.CallOption) (*eventv1.ListMyEventsResponse, error) {
	f.answer(ctx, req)
	return &eventv1.ListMyEventsResponse{}, nil
}

func (f *fakeEvent) CreateEvent(ctx context.Context, req *eventv1.CreateEventRequest, _ ...grpc.CallOption) (*eventv1.CreateEventResponse, error) {
	return &eventv1.CreateEventResponse{Event: f.answer(ctx, req)}, nil
}

func (f *fakeEvent) UpdateEvent(ctx context.Context, req *eventv1.UpdateEventRequest, _ ...grpc.CallOption) (*eventv1.UpdateEventResponse, error) {
	return &eventv1.UpdateEventResponse{Event: f.answer(ctx, req)}, nil
}

func (f *fakeEvent) SetTicketTypes(ctx context.Context, req *eventv1.SetTicketTypesRequest, _ ...grpc.CallOption) (*eventv1.SetTicketTypesResponse, error) {
	return &eventv1.SetTicketTypesResponse{Event: f.answer(ctx, req)}, nil
}

func (f *fakeEvent) PublishEvent(ctx context.Context, req *eventv1.PublishEventRequest, _ ...grpc.CallOption) (*eventv1.PublishEventResponse, error) {
	return &eventv1.PublishEventResponse{Event: f.answer(ctx, req)}, nil
}

func (f fixture) bearer(t *testing.T, role string) map[string]string {
	t.Helper()
	token, _, err := f.signer.Sign(userID, role)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"Authorization": "Bearer " + token}
}

func TestPublicEvents(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	const rest = `"venue":"Sabuga","city":"Bandung","starts_at":"2027-01-02T19:00:00Z","ends_at":"2027-01-02T21:00:00Z","status":"published",` +
		`"ticket_types":[{"ticket_type_id":"` + userID + `","name":"Reguler","price_amount":250000,"currency":"IDR","quota":100,` +
		`"sales_start_at":"2027-01-02T01:00:00Z","sales_end_at":"2027-01-02T18:00:00Z"}]}`

	w := f.send(t, http.MethodGet, eventsPath+"/"+strings.ToUpper(eventID), "", nil)
	if want := `{"data":{"event_id":"` + eventID + `","title":"Konser","description":"Keterangan",` + rest + `}`; w.Code != 200 || w.Body.String() != want {
		t.Errorf("detail: %d %s\nwant %s", w.Code, w.Body, want)
	}
	if got := f.event.got.(*eventv1.GetEventRequest).GetEventId(); got != eventID {
		t.Errorf("event ID = %q", got)
	}

	w = f.send(t, http.MethodGet, eventsPath+"?q=jazz+rock&city=Bandung&from=2027-01-01T07:00:00%2B07:00&limit=5&cursor=abc", "", nil)
	if want := `{"data":{"events":[{"event_id":"` + eventID + `","title":"Konser",` + rest + `],"next_cursor":"next"}}`; w.Code != 200 || w.Body.String() != want {
		t.Errorf("list: %d %s\nwant %s", w.Code, w.Body, want)
	}
	want := &eventv1.ListEventsRequest{
		Query: "jazz rock", City: "Bandung", Limit: 5, Cursor: "abc", From: timestamppb.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)),
	}
	if !proto.Equal(f.event.got, want) {
		t.Errorf("request = %v", f.event.got)
	}

	f.event.got = nil
	for query, field := range map[string]string{
		"limit=0": "limit", "limit=-1": "limit", "limit=x": "limit", "limit=99999999999": "limit",
		"from=besok": "from", "q=%ff": "q", "city=%ff": "city", "cursor=%ff": "cursor",
	} {
		got := requireError(t, f.send(t, http.MethodGet, eventsPath+"?"+query, "", nil), apperror.ValidationFailed)
		if len(got.Details) != 1 || got.Details[0].Field != field {
			t.Errorf("%s: details = %v", query, got.Details)
		}
	}
	for _, id := range []string{"1", "%ff", "%27%20OR%201=1"} {
		requireError(t, f.send(t, http.MethodGet, eventsPath+"/"+id, "", nil), apperror.NotFound)
	}
	if f.event.got != nil {
		t.Errorf("a bad request reached the service: %v", f.event.got)
	}
}

var organizerRoutes = []struct{ method, path, body string }{
	{"GET", organizerPath, ""},
	{"POST", organizerPath, `{"title":"Konser","description":"","venue":"Sabuga","city":"Bandung","starts_at":"2027-01-02T19:00:00Z","ends_at":"2027-01-02T21:00:00Z"}`},
	{"PATCH", organizerPath + "/" + eventID, `{"title":"Baru"}`},
	{"PUT", organizerPath + "/" + eventID + "/ticket-types", `{"ticket_types":[{"name":"VIP","price_amount":5,"quota":1,"sales_start_at":"2027-01-01T00:00:00Z","sales_end_at":"2027-01-02T00:00:00Z"}]}`},
	{"POST", organizerPath + "/" + eventID + "/publish", ""},
}

func TestOrganizerRoutesNeedTheRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	for _, route := range organizerRoutes {
		requireError(t, f.send(t, route.method, route.path, route.body, nil), apperror.InvalidAccessToken)
		for _, role := range []string{"user", "admin", ""} {
			w := f.send(t, route.method, route.path, route.body, f.bearer(t, role))
			if w.Code != 403 && w.Code != 401 {
				t.Errorf("%s %s as %q: %d", route.method, route.path, role, w.Code)
			}
		}
	}
	if f.event.got != nil {
		t.Errorf("a refused request reached the service: %v", f.event.got)
	}

	for _, route := range organizerRoutes {
		f.event.got = nil
		w := f.send(t, route.method, route.path, route.body, f.bearer(t, "organizer"))
		if w.Code >= 300 || f.event.got == nil || f.event.from.UserID != userID || f.event.from.Role != "organizer" {
			t.Errorf("%s %s: %d %s, identity %+v", route.method, route.path, w.Code, w.Body, f.event.from)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s may be cached", route.method, route.path)
		}
	}
}

func TestOrganizerRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	organizer := f.bearer(t, "organizer")

	f.send(t, "PATCH", organizerPath+"/"+eventID, `{"title":"Baru","description":"","city":null}`, organizer)
	if want := (&eventv1.UpdateEventRequest{EventId: eventID, Title: proto.String("Baru"), Description: proto.String("")}); !proto.Equal(f.event.got, want) {
		t.Errorf("patch = %v", f.event.got)
	}
	if w := f.send(t, "GET", organizerPath, "", organizer); w.Body.String() != `{"data":{"events":[],"next_cursor":""}}` {
		t.Errorf("empty list: %s", w.Body)
	}

	f.event.got = nil
	for _, tt := range []struct{ method, path, body string }{
		{"POST", organizerPath, `{"title":"x","organizer_id":"` + eventID + `"}`},
		{"POST", organizerPath, `{"title":"x","status":"published"}`},
		{"POST", organizerPath, `{"starts_at":"besok"}`},
		{"PUT", organizerPath + "/" + eventID + "/ticket-types", `{"ticket_types":[{"quota":3000000000}]}`},
		{"PUT", organizerPath + "/" + eventID + "/ticket-types", `{"ticket_types":[{"price_amount":0.5}]}`},
	} {
		requireError(t, f.send(t, tt.method, tt.path, tt.body, organizer), apperror.ValidationFailed)
	}
	requireError(t, f.send(t, "POST", organizerPath+"/x/publish", "", organizer), apperror.NotFound)
	if f.event.got != nil {
		t.Errorf("a bad request reached the service: %v", f.event.got)
	}
}
