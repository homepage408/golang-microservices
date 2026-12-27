package config

import (
	"fmt"
	"io"
	"log/slog"
)

const redacted = "[REDACTED]"

// Secret is a string that never shows its value when printed, logged or
// marshalled. Use Reveal where the real value is needed.
type Secret string

// Reveal returns the secret value.
func (s Secret) Reveal() string { return string(s) }

// Format implements fmt.Formatter, which covers every verb including %#v.
func (s Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// LogValue implements slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText implements encoding.TextMarshaler, also used by encoding/json.
func (s Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
