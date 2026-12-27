package domain

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	defaultLimit = 20
	maxLimit     = 50
	maxQuery     = 100
)

// Filter selects published events that are not over yet.
type Filter struct {
	Query string
	City  string
	// From is zero for no lower limit.
	From time.Time
}

// Check trims the texts and returns what is wrong.
func (f *Filter) Check() []Problem {
	f.Query, f.City = strings.TrimSpace(f.Query), strings.TrimSpace(f.City)
	var problems []Problem
	if f.Query != "" {
		problems = append(problems, checkText("q", f.Query, 1, maxQuery)...)
	}
	if f.City != "" {
		problems = append(problems, checkText("city", f.City, 1, maxCity)...)
	}
	return problems
}

// PageSize returns the number of events per page. 0 selects the default.
func PageSize(limit int32) (int, []Problem) {
	switch {
	case limit == 0:
		return defaultLimit, nil
	case limit < 0:
		return 0, []Problem{{"limit", "min"}}
	case limit > maxLimit:
		return 0, []Problem{{"limit", "max"}}
	}
	return int(limit), nil
}

// Cursor is the position after an event. Clients treat it as opaque. It only
// selects rows and grants no access, so it is not signed.
type Cursor struct {
	StartsAt time.Time
	ID       string
}

func (c Cursor) String() string {
	raw := strconv.FormatInt(c.StartsAt.UnixMicro(), 10) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// ParseCursor reads the result of String. An empty text is the first page.
func ParseCursor(text string) (*Cursor, []Problem) {
	if text == "" {
		return nil, nil
	}
	broken := []Problem{{"cursor", "malformed"}}
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, broken
	}
	micros, id, _ := strings.Cut(string(raw), "|")
	n, err := strconv.ParseInt(micros, 10, 64)
	parsed, idErr := uuid.Parse(id)
	if err != nil || idErr != nil {
		return nil, broken
	}
	at := time.UnixMicro(n).UTC()
	// PostgreSQL rejects years far outside of this range.
	if at.Year() < 1 || at.Year() > 9999 {
		return nil, broken
	}
	return &Cursor{at, parsed.String()}, nil
}
