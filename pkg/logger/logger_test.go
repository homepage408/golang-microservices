package logger

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestNewWritesJSONWithServiceFields(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	log := New(&out, slog.LevelInfo, "auth-service", "local")

	log.Debug("hidden")
	log.Info("started", "request_id", "r-1")

	var record map[string]any
	if err := json.Unmarshal(out.Bytes(), &record); err != nil {
		t.Fatalf("output is not a single JSON record: %v\n%s", err, out.String())
	}
	want := map[string]string{
		"level": "INFO", "msg": "started", "service": "auth-service", "env": "local", "request_id": "r-1",
	}
	for key, value := range want {
		if record[key] != value {
			t.Errorf("%s = %v, want %s", key, record[key], value)
		}
	}
	if _, ok := record["time"]; !ok {
		t.Error("time is missing")
	}
}

func TestNewRedactsSensitiveAttributes(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	log := New(&out, slog.LevelInfo, "auth-service", "local")

	const value = "do-not-log-me"
	log.With("Authorization", value).Info("request",
		"password", value,
		slog.Group("http", "Cookie", value, "refresh_token", value),
	)

	if strings.Contains(out.String(), value) {
		t.Errorf("sensitive value was logged: %s", out.String())
	}
	if got := strings.Count(out.String(), redacted); got != 4 {
		t.Errorf("redacted %d attributes, want 4: %s", got, out.String())
	}
}
