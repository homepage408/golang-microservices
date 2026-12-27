//go:build integration

package usecase_test

import (
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/redisx"
	"github.com/homepage408/golang-microservices/pkg/testkit"
	"github.com/homepage408/golang-microservices/services/event-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/event-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/event-service/internal/usecase"
)

const (
	alice = "01941f29-7c00-7000-8000-00000000000a"
	bob   = "01941f29-7c00-7000-8000-00000000000b"
)

type suite struct {
	*usecase.Events
	db *pgxpool.Pool
}

func requireCode(t *testing.T, what string, err error, want apperror.Code) {
	t.Helper()
	if err == nil || apperror.From(err).Code != want {
		t.Errorf("%s: %v, want %s", what, err, want)
	}
}

func details(title string, start time.Time) domain.Details {
	return domain.Details{Title: title, Description: "Keterangan", Venue: "Sabuga", City: "Bandung", StartsAt: start, EndsAt: start.Add(2 * time.Hour)}
}

func tickets(price int64, start time.Time) []domain.TicketType {
	from, to := time.Now().Add(-time.Hour), start.Add(-time.Hour)
	return []domain.TicketType{
		{Name: "VIP", PriceAmount: 2 * price, Quota: 10, SalesStartAt: from, SalesEndAt: to},
		{Name: "Reguler", PriceAmount: price, Quota: 100, SalesStartAt: from, SalesEndAt: to},
	}
}

func (s suite) draft(t *testing.T, d domain.Details) domain.Event {
	t.Helper()
	e, err := s.Create(t.Context(), alice, d)
	if err != nil {
		t.Fatal(err)
	}
	e, err = s.SetTicketTypes(t.Context(), e.ID, alice, tickets(250_000, d.StartsAt))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (s suite) published(t *testing.T, d domain.Details) domain.Event {
	t.Helper()
	e, err := s.Publish(t.Context(), s.draft(t, d).ID, alice)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (s suite) messages(t *testing.T, eventID string) []*eventsv1.EventPublished {
	t.Helper()
	rows, err := s.db.Query(t.Context(), `SELECT payload FROM outbox_events WHERE message_key = $1 AND topic = 'event.published'`, eventID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []*eventsv1.EventPublished
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		m := &eventsv1.EventPublished{}
		if err := protojson.Unmarshal(raw, m); err != nil {
			t.Fatal(err)
		}
		result = append(result, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func requireMessage(t *testing.T, m *eventsv1.EventPublished, e domain.Event) {
	t.Helper()
	same := m.GetSubjectEventId() == e.ID && m.GetTitle() == e.Title && m.GetEventId() != "" && m.GetEventId() != e.ID &&
		m.GetOccurredAt().IsValid() && len(m.GetTicketTypes()) == len(e.TicketTypes)
	for i := 0; same && i < len(e.TicketTypes); i++ {
		got, want := m.GetTicketTypes()[i], e.TicketTypes[i]
		same = got.GetTicketTypeId() == want.ID && got.GetName() == want.Name && got.GetPriceAmount() == want.PriceAmount &&
			got.GetCurrency() == "IDR" && got.GetQuota() == want.Quota &&
			got.GetSalesStartAt().AsTime().Equal(want.SalesStartAt) && got.GetSalesEndAt().AsTime().Equal(want.SalesEndAt)
	}
	if !same {
		t.Errorf("message %v\ndiffers from the event %+v", m, e)
	}
}

func TestEvents(t *testing.T) {
	t.Parallel()
	pg := testkit.StartPostgres(t)
	pg.Migrate(t, "event")
	server := testkit.StartRedis(t)
	redis := redisx.New(server.Config)
	t.Cleanup(func() { _ = redis.Close() })
	log := slog.New(slog.DiscardHandler)
	db := pg.Open(t, "event")
	s := suite{usecase.New(repository.NewEvents(db), repository.NewCache(redis, 5*time.Minute, log), log), db}
	start := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
	key := func(e domain.Event) string { return "event:detail:v1:" + e.ID }

	t.Run("only the owner reaches a draft", func(t *testing.T) {
		e := s.draft(t, details("Rahasia Alice", start))
		title := "Dibajak"
		_, err := s.Update(t.Context(), e.ID, bob, domain.Change{Title: &title})
		requireCode(t, "update", err, apperror.NotFound)
		_, err = s.SetTicketTypes(t.Context(), e.ID, bob, nil)
		requireCode(t, "set ticket types", err, apperror.NotFound)
		_, err = s.Publish(t.Context(), e.ID, bob)
		requireCode(t, "publish", err, apperror.NotFound)
		_, err = s.Get(t.Context(), e.ID)
		requireCode(t, "public detail", err, apperror.NotFound)

		if n := redis.Exists(t.Context(), key(e)).Val(); n != 0 {
			t.Error("a draft is in the cache")
		}
		if page, err := s.List(t.Context(), domain.Filter{Query: "rahasia"}, 0, ""); err != nil || len(page.Events) != 0 {
			t.Errorf("public list: %v, %v", page, err)
		}
		if page, err := s.ListMine(t.Context(), bob, 0, ""); err != nil || len(page.Events) != 0 {
			t.Errorf("list of bob: %v, %v", page, err)
		}
		page, err := s.ListMine(t.Context(), alice, 0, "")
		if err != nil || len(page.Events) != 1 || page.Events[0].Title != "Rahasia Alice" || len(page.Events[0].TicketTypes) != 2 {
			t.Errorf("list of alice: %+v, %v", page, err)
		}
	})

	t.Run("ticket types are replaced", func(t *testing.T) {
		e := s.draft(t, details("Ganti Tiket", start))
		if e.TicketTypes[0].Name != "VIP" || e.TicketTypes[1].Name != "Reguler" {
			t.Errorf("the order changed: %+v", e.TicketTypes)
		}
		e, err := s.SetTicketTypes(t.Context(), e.ID, alice, tickets(100_000, start)[1:])
		if err != nil || len(e.TicketTypes) != 1 || e.TicketTypes[0].PriceAmount != 100_000 {
			t.Fatalf("%+v, %v", e.TicketTypes, err)
		}
		bad := tickets(1, start)
		bad[1].Quota = 0
		_, err = s.SetTicketTypes(t.Context(), e.ID, alice, bad)
		requireCode(t, "quota 0", err, apperror.ValidationFailed)
		title := "Ganti Judul"
		e, err = s.Update(t.Context(), e.ID, alice, domain.Change{Title: &title})
		if err != nil || e.Title != title || e.City != "Bandung" || len(e.TicketTypes) != 1 {
			t.Errorf("after an update: %+v, %v", e, err)
		}
		if _, err := s.SetTicketTypes(t.Context(), e.ID, alice, nil); err != nil {
			t.Fatal(err)
		}
		_, err = s.Publish(t.Context(), e.ID, alice)
		requireCode(t, "publish without tickets", err, apperror.EventNotPublishable)
		if m := s.messages(t, e.ID); len(m) != 0 {
			t.Errorf("a refused event was announced: %v", m)
		}
	})

	t.Run("published events are cached and never change", func(t *testing.T) {
		e := s.published(t, details("Konser Terbit", start))
		title := "Judul baru"
		_, err := s.Update(t.Context(), e.ID, alice, domain.Change{Title: &title})
		requireCode(t, "update", err, apperror.EventNotEditable)
		_, err = s.SetTicketTypes(t.Context(), e.ID, alice, tickets(1, start))
		requireCode(t, "set ticket types", err, apperror.EventNotEditable)
		_, err = s.Publish(t.Context(), e.ID, alice)
		requireCode(t, "publish again", err, apperror.EventNotEditable)

		same := func(step string) {
			t.Helper()
			got, err := s.Get(t.Context(), e.ID)
			if err != nil || got.Details != e.Details || got.Status != domain.Published || !slices.Equal(got.TicketTypes, e.TicketTypes) {
				t.Errorf("%s: %+v, %v\nwant %+v", step, got, err, e)
			}
		}
		same("from the database")
		if ttl := redis.TTL(t.Context(), key(e)).Val(); ttl < 4*time.Minute || ttl > 6*time.Minute {
			t.Errorf("the cache entry expires in %s", ttl)
		}
		same("from the cache")
		if err := redis.Set(t.Context(), key(e), `{"ID":"`+e.ID+`","Status":"draft"}`, time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		same("with a wrong cache entry")
	})

	t.Run("publishing at the same time announces once", func(t *testing.T) {
		e := s.draft(t, details("Terbit Sekali", start))
		// Connecting is slow on a busy machine, so it happens one by one before.
		var conns []*pgxpool.Conn
		for range db.Config().MaxConns {
			conn, err := db.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			conns = append(conns, conn)
		}
		for _, conn := range conns {
			conn.Release()
		}
		var wg sync.WaitGroup
		errs := make([]error, 10)
		for i := range errs {
			wg.Go(func() { _, errs[i] = s.Publish(t.Context(), e.ID, alice) })
		}
		wg.Wait()
		succeeded := 0
		for _, err := range errs {
			if err == nil {
				succeeded++
			} else {
				requireCode(t, "losing request", err, apperror.EventNotEditable)
			}
		}
		if m := s.messages(t, e.ID); succeeded != 1 || len(m) != 1 {
			t.Errorf("%d requests succeeded, %d messages", succeeded, len(m))
		}
	})

	t.Run("the message equals the database", func(t *testing.T) {
		for i := range 20 {
			e := s.draft(t, details("Balapan", start))
			var wg sync.WaitGroup
			var setErr, publishErr error
			wg.Go(func() { _, setErr = s.SetTicketTypes(t.Context(), e.ID, alice, tickets(int64(300_000+i), start)) })
			wg.Go(func() { _, publishErr = s.Publish(t.Context(), e.ID, alice) })
			wg.Wait()
			if publishErr != nil {
				t.Fatal(publishErr)
			}
			if setErr != nil {
				requireCode(t, "late change", setErr, apperror.EventNotEditable)
			}
			stored, err := repository.NewEvents(db).Published(t.Context(), e.ID)
			if err != nil {
				t.Fatal(err)
			}
			m := s.messages(t, e.ID)
			if len(m) != 1 {
				t.Fatalf("%d messages", len(m))
			}
			requireMessage(t, m[0], stored)
		}
	})

	t.Run("pages", func(t *testing.T) {
		// Five events start at the same time, two later.
		want := map[string]bool{}
		for i := range 7 {
			d := details(fmt.Sprintf("Halaman %d", i), start.Add(time.Duration(i/5)*time.Hour))
			d.City = "Kota Halaman"
			want[s.published(t, d).ID] = true
		}
		var got []domain.Event
		cursor := ""
		for {
			page, err := s.List(t.Context(), domain.Filter{City: "kota halaman"}, 2, cursor)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, page.Events...)
			if cursor = page.Next; cursor == "" {
				break
			}
			if len(got) > 10 {
				t.Fatal("the list does not end")
			}
		}
		for i, e := range got {
			if !want[e.ID] || i > 0 && e.StartsAt.Before(got[i-1].StartsAt) || e.Description != "" || len(e.TicketTypes) != 2 {
				t.Errorf("event %d: %+v", i, e)
			}
			delete(want, e.ID)
		}
		if len(got) != 7 || len(want) != 0 {
			t.Errorf("%d events listed, %d missing", len(got), len(want))
		}

		mine, seen := "", map[string]bool{}
		for {
			page, err := s.ListMine(t.Context(), alice, 3, mine)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range page.Events {
				if seen[e.ID] {
					t.Fatalf("%s is listed twice", e.ID)
				}
				seen[e.ID] = true
			}
			if mine = page.Next; mine == "" {
				break
			}
		}
		var total int
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE organizer_id = $1`, alice).Scan(&total); err != nil {
			t.Fatal(err)
		}
		if len(seen) != total {
			t.Errorf("%d of %d own events listed", len(seen), total)
		}
	})

	t.Run("search", func(t *testing.T) {
		d := details("Festival Wayang", start)
		d.Venue, d.City = "Gedung Kesenian", "Surakarta"
		e := s.published(t, d)
		later := start.Add(time.Second)
		for _, tt := range []struct {
			filter domain.Filter
			found  bool
		}{
			{domain.Filter{Query: "WAYANG"}, true},
			{domain.Filter{Query: "kesenian festival"}, true},
			{domain.Filter{Query: "surakarta -wayang"}, false},
			{domain.Filter{Query: "wayan"}, false},
			{domain.Filter{Query: "wayang", City: " SURAKARTA "}, true},
			{domain.Filter{Query: "wayang", City: "Surabaya"}, false},
			{domain.Filter{Query: "wayang", From: start}, true},
			{domain.Filter{Query: "wayang", From: later}, false},
		} {
			page, err := s.List(t.Context(), tt.filter, 0, "")
			if err != nil || len(page.Events) > 1 || (len(page.Events) == 1 && page.Events[0].ID == e.ID) != tt.found {
				t.Errorf("%+v: %+v, %v", tt.filter, page.Events, err)
			}
		}
		for _, q := range []string{`'`, `"`, `& | ! ( ) : * <->`, `a' OR '1'='1`, `\`, `%_`, `:*`, `"tidak ditutup`, "🎵"} {
			if _, err := s.List(t.Context(), domain.Filter{Query: q, City: q}, 0, ""); err != nil {
				t.Errorf("%q: %v", q, err)
			}
		}
		_, err := s.List(t.Context(), domain.Filter{Query: "a\x00"}, 51, "rusak")
		requireCode(t, "bad input", err, apperror.ValidationFailed)
		if n := len(apperror.From(err).Fields); n != 3 {
			t.Errorf("%d problems reported, want 3", n)
		}
	})

	t.Run("events that are over are not listed", func(t *testing.T) {
		d := details("Sudah Usai", start)
		e := s.published(t, d)
		if _, err := db.Exec(t.Context(), `UPDATE events SET starts_at = now() - interval '2 hours', ends_at = now() - interval '1 second' WHERE id = $1`, e.ID); err != nil {
			t.Fatal(err)
		}
		if page, err := s.List(t.Context(), domain.Filter{Query: "usai"}, 0, ""); err != nil || len(page.Events) != 0 {
			t.Errorf("%+v, %v", page, err)
		}
		if _, err := s.Get(t.Context(), e.ID); err != nil {
			t.Errorf("the detail must stay available: %v", err)
		}
	})

	t.Run("without Redis", func(t *testing.T) {
		e := s.published(t, details("Tanpa Redis", start))
		server.Stop(t)
		if _, err := s.Get(t.Context(), e.ID); err != nil {
			t.Error(err)
		}
	})
}
