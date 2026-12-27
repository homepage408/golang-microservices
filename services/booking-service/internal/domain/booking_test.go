package domain

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

const (
	event = "01941f29-7c00-7000-8000-0000000000e1"
	typeA = "01941f29-7c00-7000-8000-00000000000a"
	typeB = "01941f29-7c00-7000-8000-00000000000b"
	key   = "kunci-0123456789"
)

func TestNewOrder(t *testing.T) {
	t.Parallel()
	valid := []Wish{{typeA, 1}}
	for name, tt := range map[string]struct {
		event, key string
		wishes     []Wish
		want       []Problem
	}{
		"one ticket":     {event, key, valid, nil},
		"four tickets":   {event, key, []Wish{{typeA, 3}, {typeB, 1}}, nil},
		"longest key":    {event, strings.Repeat("k", 100), valid, nil},
		"no items":       {event, key, nil, []Problem{{"items", "required"}}},
		"zero":           {event, key, []Wish{{typeA, 0}}, []Problem{{"items[0].quantity", "min"}}},
		"negative":       {event, key, []Wish{{typeA, 4}, {typeB, -1}}, []Problem{{"items[1].quantity", "min"}}},
		"five":           {event, key, []Wish{{typeA, 5}}, []Problem{{"items[0].quantity", "max"}}},
		"five together":  {event, key, []Wish{{typeA, 4}, {typeB, 1}}, []Problem{{"items", "max_4_tickets"}}},
		"huge":           {event, key, []Wish{{typeA, 1<<31 - 1}, {typeB, 1<<31 - 1}}, []Problem{{"items[0].quantity", "max"}, {"items[1].quantity", "max"}}},
		"same type":      {event, key, []Wish{{typeA, 1}, {strings.ToUpper(typeA), 1}}, []Problem{{"items[1].ticket_type_id", "duplicate"}}},
		"too many items": {event, key, make([]Wish, 5), []Problem{{"items", "max"}}},
		"malformed IDs":  {"x", key, []Wish{{"y", 1}}, []Problem{{"event_id", "uuid"}, {"items[0].ticket_type_id", "uuid"}}},
		"short key":      {event, key[:15], valid, []Problem{{"Idempotency-Key", "16_to_100_visible_ascii_characters"}}},
		"long key":       {event, strings.Repeat("k", 101), valid, []Problem{{"Idempotency-Key", "16_to_100_visible_ascii_characters"}}},
		"key with space": {event, key + " x", valid, []Problem{{"Idempotency-Key", "16_to_100_visible_ascii_characters"}}},
	} {
		if _, got := NewOrder("user", tt.event, tt.key, tt.wishes); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
	}
}

func TestOrderHash(t *testing.T) {
	t.Parallel()
	hash := func(event string, wishes ...Wish) []byte {
		o, problems := NewOrder("user", event, key, wishes)
		if len(problems) > 0 {
			t.Fatal(problems)
		}
		return o.Hash()
	}
	base := hash(event, Wish{typeA, 1}, Wish{typeB, 2})
	if !bytes.Equal(base, hash(strings.ToUpper(event), Wish{strings.ToUpper(typeB), 2}, Wish{typeA, 1})) {
		t.Error("order and spelling must not matter")
	}
	for name, other := range map[string][]byte{
		"quantities": hash(event, Wish{typeA, 2}, Wish{typeB, 1}),
		"items":      hash(event, Wish{typeA, 1}),
		"event":      hash(typeA, Wish{typeA, 1}, Wish{typeB, 2}),
	} {
		if bytes.Equal(base, other) {
			t.Errorf("other %s give the same hash", name)
		}
	}
}

func TestPage(t *testing.T) {
	t.Parallel()
	for limit, want := range map[int32]int{0: 20, 1: 1, 50: 50} {
		if size, _, problems := Page(limit, ""); size != want || problems != nil {
			t.Errorf("%d: %d, %v", limit, size, problems)
		}
	}
	for _, tt := range []struct {
		limit  int32
		cursor string
	}{{-1, ""}, {51, ""}, {1, "x"}} {
		if _, _, problems := Page(tt.limit, tt.cursor); len(problems) != 1 {
			t.Errorf("%+v: %v", tt, problems)
		}
	}
}
