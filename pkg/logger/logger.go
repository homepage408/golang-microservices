// Package logger builds the structured JSON logger used by all services.
package logger

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/homepage408/golang-microservices/pkg/requestid"
)

const redacted = "[REDACTED]"

// sensitiveKeys are attribute names whose value is never written. This is a
// safety net; callers must not log these values in the first place.
var sensitiveKeys = map[string]struct{}{
	"password":      {},
	"password_hash": {},
	"secret":        {},
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"authorization": {},
	"cookie":        {},
	"set-cookie":    {},
	"api_key":       {},
	"private_key":   {},
	"ticket_code":   {},
}

// New returns a JSON logger that adds the service and environment to every
// record, and the request ID to records logged with a request context.
func New(w io.Writer, level slog.Leveler, service, env string) *slog.Logger {
	handler := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: redact,
	})
	return slog.New(contextHandler{handler}).With("service", service, "env", env)
}

func redact(_ []string, a slog.Attr) slog.Attr {
	if _, ok := sensitiveKeys[strings.ToLower(a.Key)]; ok {
		return slog.String(a.Key, redacted)
	}
	return a
}

type attrsKey struct{}

// With returns a context that adds attrs to every record logged with it.
func With(ctx context.Context, attrs ...slog.Attr) context.Context {
	previous, _ := ctx.Value(attrsKey{}).([]slog.Attr)
	return context.WithValue(ctx, attrsKey{}, append(slices.Clip(previous), attrs...))
}

// contextHandler adds the request ID and the attributes found in the context.
type contextHandler struct{ slog.Handler }

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := requestid.FromContext(ctx); id != "" {
		r = r.Clone()
		r.AddAttrs(slog.String("request_id", id))
	}
	if attrs, _ := ctx.Value(attrsKey{}).([]slog.Attr); len(attrs) > 0 {
		r = r.Clone()
		r.AddAttrs(attrs...)
	}
	return h.Handler.Handle(ctx, r)
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}
