//go:build integration

package e2e

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IBM/sarama"
	"google.golang.org/protobuf/encoding/protojson"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/testkit"
)

// organizer returns a logged-in user whose token has the role organizer.
func (p *platform) organizer(t *testing.T, ip, email string) *browser {
	t.Helper()
	b := p.browser(t, ip)
	b.signUp(t, email)
	admin := exec.CommandContext(t.Context(), filepath.Join(p.bin, "admin"), "grant-organizer", email) //nolint:gosec // built by start
	admin.Env, admin.Stdin = p.authEnv, strings.NewReader("yes\n")
	if out, err := admin.CombinedOutput(); err != nil {
		t.Fatalf("admin: %v\n%s", err, out)
	}
	b.expect(t, "POST", "/auth/refresh", "", 200, "")
	return b
}

// next waits for one message in any partition of a topic.
func next(t *testing.T, kafka *testkit.Kafka, topic string) *sarama.ConsumerMessage {
	t.Helper()
	consumer, err := sarama.NewConsumerFromClient(kafka.Client(t))
	if err != nil {
		t.Fatal(err)
	}
	partitions, err := consumer.Partitions(topic)
	if err != nil {
		t.Fatal(err)
	}
	found := make(chan *sarama.ConsumerMessage, 10)
	for _, partition := range partitions {
		pc, err := consumer.ConsumePartition(topic, partition, sarama.OffsetOldest)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = pc.Close() }()
		go func() {
			for m := range pc.Messages() {
				select {
				case found <- m:
				default:
				}
			}
		}()
	}
	select {
	case m := <-found:
		return m
	case <-time.After(30 * time.Second):
		t.Fatalf("nothing arrived in %s", topic)
		return nil
	}
}

func listed(r reply) []any {
	list, _ := r.Data["events"].([]any)
	return list
}

// TestOrganizer covers milestone 5: an organizer publishes an event, and the
// public finds it.
func TestOrganizer(t *testing.T) {
	t.Parallel()
	kafka := testkit.NewKafka(t)
	kafka.Start(t)
	kafka.CreateTopics(t, events.Topics()...)
	p := start(t, kafka.Config.Brokers[0])
	owner := p.organizer(t, "198.51.100.20", "eo-a@example.com")
	rival := p.organizer(t, "198.51.100.21", "eo-b@example.com")
	user := p.browser(t, "198.51.100.22")
	user.signUp(t, "pembeli@example.com")
	public := p.browser(t, "198.51.100.23")

	begin := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
	at := func(d time.Duration) string { return begin.Add(d).Format(time.RFC3339) }
	draft := fmt.Sprintf(`{"title":"Konser Jazz","description":"Malam jazz","venue":"Sabuga","city":"Bandung","starts_at":%q,"ends_at":%q}`, at(0), at(2*time.Hour))
	types := fmt.Sprintf(`{"ticket_types":[{"name":"Reguler","price_amount":250000,"quota":100,"sales_start_at":%q,"sales_end_at":%q}]}`, at(-80*time.Hour), at(-time.Hour))

	const mine = "/organizer/events"
	public.expect(t, "POST", mine, draft, 401, "INVALID_ACCESS_TOKEN")
	user.expect(t, "POST", mine, draft, 403, "FORBIDDEN")
	created := owner.expect(t, "POST", mine, draft, 201, "")
	id, _ := created.Data["event_id"].(string)
	if id == "" || created.Data["status"] != "draft" {
		t.Fatalf("created = %v", created.Data)
	}
	path := mine + "/" + id

	hidden := func(step string) {
		t.Helper()
		public.expect(t, "GET", "/events/"+id, "", 404, "NOT_FOUND")
		if n := len(listed(public.expect(t, "GET", "/events?q=jazz", "", 200, ""))); n != 0 {
			t.Errorf("%s: %d events are public", step, n)
		}
	}
	hidden("new draft")
	owner.expect(t, "POST", path+"/publish", "", 409, "EVENT_NOT_PUBLISHABLE")
	for _, step := range []struct{ method, path, body string }{
		{"PATCH", path, `{"title":"Dibajak"}`}, {"PUT", path + "/ticket-types", types}, {"POST", path + "/publish", ""},
	} {
		rival.expect(t, step.method, step.path, step.body, 404, "NOT_FOUND")
		user.expect(t, step.method, step.path, step.body, 403, "FORBIDDEN")
		public.expect(t, step.method, step.path, step.body, 401, "INVALID_ACCESS_TOKEN")
	}
	owner.expect(t, "PATCH", path, `{"title":"Konser Jazz Akbar"}`, 200, "")
	owner.expect(t, "PUT", path+"/ticket-types", types, 200, "")
	hidden("complete draft")
	if n := len(listed(owner.expect(t, "GET", mine, "", 200, ""))); n != 1 {
		t.Errorf("the owner sees %d events", n)
	}
	if n := len(listed(rival.expect(t, "GET", mine, "", 200, ""))); n != 0 {
		t.Errorf("the rival sees %d events", n)
	}

	if r := owner.expect(t, "POST", path+"/publish", "", 200, ""); r.Data["status"] != "published" {
		t.Errorf("published = %v", r.Data)
	}
	owner.expect(t, "POST", path+"/publish", "", 409, "EVENT_NOT_EDITABLE")
	owner.expect(t, "PATCH", path, `{"title":"Terlambat"}`, 409, "EVENT_NOT_EDITABLE")
	owner.expect(t, "PUT", path+"/ticket-types", types, 409, "EVENT_NOT_EDITABLE")

	found := listed(public.expect(t, "GET", "/events?q=akbar&city=bandung&from="+at(-time.Hour), "", 200, ""))
	if len(found) != 1 {
		t.Fatalf("the public finds %d events", len(found))
	}
	for range 2 { // from the database, then from the cache
		detail := public.expect(t, "GET", "/events/"+id, "", 200, "").Data
		if detail["title"] != "Konser Jazz Akbar" || detail["description"] != "Malam jazz" || detail["starts_at"] != at(0) {
			t.Errorf("detail = %v", detail)
		}
	}

	m := next(t, kafka, events.EventPublished)
	payload := &eventsv1.EventPublished{}
	if err := protojson.Unmarshal(m.Value, payload); err != nil {
		t.Fatal(err)
	}
	if string(m.Key) != id || payload.GetSubjectEventId() != id || payload.GetTitle() != "Konser Jazz Akbar" || len(payload.GetTicketTypes()) != 1 {
		t.Fatalf("message = %s: %s", m.Key, m.Value)
	}
	if tt := payload.GetTicketTypes()[0]; tt.GetTicketTypeId() == "" || tt.GetName() != "Reguler" || tt.GetPriceAmount() != 250_000 ||
		tt.GetCurrency() != "IDR" || tt.GetQuota() != 100 || tt.GetSalesEndAt().AsTime() != begin.Add(-time.Hour) {
		t.Errorf("ticket type = %v", tt)
	}
}
