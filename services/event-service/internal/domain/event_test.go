package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func details() Details {
	return Details{Title: "Konser Jazz", Venue: "Sabuga", City: "Bandung", StartsAt: now.Add(48 * time.Hour), EndsAt: now.Add(50 * time.Hour)}
}

func ticket() TicketType {
	return TicketType{Name: "Reguler", PriceAmount: 250_000, Quota: 100, SalesStartAt: now, SalesEndAt: now.Add(24 * time.Hour)}
}

func problems(err error) []Problem {
	var rule *RuleError
	if errors.As(err, &rule) {
		return rule.Problems
	}
	return nil
}

func TestDetails(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(*Details)
		want   []Problem
	}{
		"valid":                   {func(*Details) {}, nil},
		"shortest title":          {func(d *Details) { d.Title = " abc " }, nil},
		"title too short":         {func(d *Details) { d.Title = " ab " }, []Problem{{"title", "min"}}},
		"longest title":           {func(d *Details) { d.Title = strings.Repeat("é", 150) }, nil},
		"title too long":          {func(d *Details) { d.Title = strings.Repeat("a", 151) }, []Problem{{"title", "max"}}},
		"line break in title":     {func(d *Details) { d.Title = "Konser\nJazz" }, []Problem{{"title", "control_characters"}}},
		"line break in text":      {func(d *Details) { d.Description = "satu\r\n\tdua" }, nil},
		"NUL in text":             {func(d *Details) { d.Description = "a\x00b" }, []Problem{{"description", "control_characters"}}},
		"text too long":           {func(d *Details) { d.Description = strings.Repeat("a", 5001) }, []Problem{{"description", "max"}}},
		"blank venue and city":    {func(d *Details) { d.Venue, d.City = " ", "" }, []Problem{{"venue", "required"}, {"city", "required"}}},
		"no times":                {func(d *Details) { d.StartsAt, d.EndsAt = time.Time{}, time.Time{} }, []Problem{{"starts_at", "required"}, {"ends_at", "required"}}},
		"ends when it starts":     {func(d *Details) { d.EndsAt = d.StartsAt }, []Problem{{"ends_at", "must_be_after_starts_at"}}},
		"ends within same second": {func(d *Details) { d.EndsAt = d.StartsAt.Add(time.Millisecond) }, []Problem{{"ends_at", "must_be_after_starts_at"}}},
	} {
		d := details()
		tt.change(&d)
		_, err := NewEvent("organizer", d)
		if got := problems(err); !slices.Equal(got, tt.want) || (err != nil) != (len(tt.want) > 0) {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
	}
}

func TestSetTicketTypes(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(*TicketType)
		want   []Problem
	}{
		"lowest values":  {func(t *TicketType) { t.PriceAmount, t.Quota = 1, 1 }, nil},
		"highest values": {func(t *TicketType) { t.PriceAmount, t.Quota = maxPrice, maxQuota }, nil},
		"zero":           {func(t *TicketType) { t.PriceAmount, t.Quota = 0, 0 }, []Problem{{"ticket_types[1].price_amount", "min"}, {"ticket_types[1].quota", "min"}}},
		"negative":       {func(t *TicketType) { t.PriceAmount, t.Quota = -1, -1 }, []Problem{{"ticket_types[1].price_amount", "min"}, {"ticket_types[1].quota", "min"}}},
		"too high":       {func(t *TicketType) { t.PriceAmount, t.Quota = maxPrice+1, maxQuota+1 }, []Problem{{"ticket_types[1].price_amount", "max"}, {"ticket_types[1].quota", "max"}}},
		"same name":      {func(t *TicketType) { t.Name = " reguler" }, []Problem{{"ticket_types[1].name", "duplicate"}}},
		"no sales":       {func(t *TicketType) { t.SalesEndAt = t.SalesStartAt }, []Problem{{"ticket_types[1].sales_end_at", "must_be_after_sales_start_at"}}},
	} {
		second := ticket()
		second.Name = "VIP"
		tt.change(&second)
		e := Event{Status: Draft, Details: details()}
		err := e.SetTicketTypes([]TicketType{ticket(), second})
		if got := problems(err); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
		if saved := len(e.TicketTypes) == 2; saved != (len(tt.want) == 0) {
			t.Errorf("%s: %d ticket types", name, len(e.TicketTypes))
		}
	}

	e := Event{Status: Draft}
	if err := e.SetTicketTypes(make([]TicketType, 11)); !slices.Equal(problems(err), []Problem{{"ticket_types", "max"}}) {
		t.Errorf("11 types: %v", err)
	}
	if err := e.SetTicketTypes(nil); err != nil {
		t.Errorf("no types: %v", err)
	}
}

func TestPublish(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(*Event)
		want   []Problem
	}{
		"valid":                  {func(*Event) {}, nil},
		"sales end at the start": {func(e *Event) { e.TicketTypes[0].SalesEndAt = e.StartsAt }, nil},
		"no tickets":             {func(e *Event) { e.TicketTypes = nil }, []Problem{{"ticket_types", "required"}}},
		"starts now":             {func(e *Event) { e.StartsAt = now; e.TicketTypes = nil }, []Problem{{"starts_at", "must_be_in_the_future"}, {"ticket_types", "required"}}},
		"sales end too late":     {func(e *Event) { e.TicketTypes[0].SalesEndAt = e.StartsAt.Add(time.Second) }, []Problem{{"ticket_types[0].sales_end_at", "must_not_be_after_starts_at"}}},
		"sales are over":         {func(e *Event) { e.TicketTypes[0].SalesEndAt = now }, []Problem{{"ticket_types[0].sales_end_at", "must_be_in_the_future"}}},
	} {
		e := Event{Status: Draft, Details: details(), TicketTypes: []TicketType{ticket()}}
		tt.change(&e)
		err := e.Publish(now)
		if got := problems(err); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
		if published := e.Status == Published; published != (err == nil) || err != nil && !errors.Is(err, ErrNotPublishable) {
			t.Errorf("%s: status %s, %v", name, e.Status, err)
		}
	}

	e := Event{Status: Published, Details: details()}
	title := "Judul baru"
	for name, err := range map[string]error{
		"publish": e.Publish(now), "change": e.Apply(Change{Title: &title}), "tickets": e.SetTicketTypes(nil),
	} {
		if !errors.Is(err, ErrNotEditable) {
			t.Errorf("%s after publishing: %v", name, err)
		}
	}
}

func TestApplyKeepsMissingFields(t *testing.T) {
	t.Parallel()
	e := Event{Status: Draft, Details: details()}
	title, empty := " Judul baru ", ""
	if err := e.Apply(Change{Title: &title}); err != nil {
		t.Fatal(err)
	}
	want := details()
	want.Title = "Judul baru"
	if e.Details != want {
		t.Errorf("details = %+v", e.Details)
	}
	if err := e.Apply(Change{City: &empty}); !errors.Is(err, ErrInvalid) || e.City != want.City {
		t.Errorf("an empty city: %v, city %q", err, e.City)
	}
}

func TestCursor(t *testing.T) {
	t.Parallel()
	want := Cursor{now, "01941f29-7c00-7000-8000-000000000001"}
	got, bad := ParseCursor(want.String())
	if bad != nil || !got.StartsAt.Equal(want.StartsAt) || got.ID != want.ID {
		t.Errorf("got %v, %v", got, bad)
	}
	if got, bad := ParseCursor(""); got != nil || bad != nil {
		t.Errorf("empty: %v, %v", got, bad)
	}
	// "x", "1|x", "|", and a year that PostgreSQL does not know.
	for _, text := range []string{"!", "eA", "MXx4", "fA", Cursor{time.UnixMicro(1 << 62), want.ID}.String(), want.String() + "="} {
		if _, bad := ParseCursor(text); len(bad) != 1 {
			t.Errorf("%q was accepted", text)
		}
	}
}

func TestPageSize(t *testing.T) {
	t.Parallel()
	for limit, want := range map[int32]int{0: 20, 1: 1, 50: 50, 51: 0, -1: 0} {
		if got, bad := PageSize(limit); got != want || (bad != nil) != (want == 0) {
			t.Errorf("%d: %d, %v", limit, got, bad)
		}
	}
}
