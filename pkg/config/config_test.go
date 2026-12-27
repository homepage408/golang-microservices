package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type testConfig struct {
	Base
	Host     string `env:"TEST_HOST,required,notEmpty"`
	Port     int    `env:"TEST_PORT" envDefault:"5432"`
	Password Secret `env:"TEST_PASSWORD,required,notEmpty"`
	Invalid  bool   `env:"TEST_INVALID"`
}

func (c testConfig) Validate() error {
	if c.Invalid {
		return errors.New("TEST_INVALID is set")
	}
	return c.Base.Validate()
}

func setValid(t *testing.T) {
	t.Helper()
	t.Setenv("ENV", "local")
	t.Setenv("TEST_HOST", "db")
	t.Setenv("TEST_PASSWORD", "s3cr3t-value")
}

func TestLoad(t *testing.T) {
	setValid(t)
	t.Setenv("LOG_LEVEL", "debug")

	cfg, err := Load[testConfig]()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Env != Local || cfg.LogLevel != slog.LevelDebug || cfg.ShutdownTimeout != 20*time.Second {
		t.Errorf("unexpected base config: %+v", cfg.Base)
	}
	if cfg.Host != "db" || cfg.Port != 5432 || cfg.Password.Reveal() != "s3cr3t-value" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	t.Setenv("ENV", "prod")
	t.Setenv("TEST_PORT", "abc")
	t.Setenv("TEST_PASSWORD", "")

	_, err := Load[testConfig]()
	if err == nil {
		t.Fatal("Load() succeeded, want an error")
	}
	for _, want := range []string{"prod", "TEST_HOST", "Port", "TEST_PASSWORD"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}

func TestLoadRequiresEnvironment(t *testing.T) {
	setValid(t)
	t.Setenv("ENV", "")

	if _, err := Load[testConfig](); err == nil {
		t.Fatal("Load() accepted an empty ENV")
	}
}

func TestLoadRunsValidate(t *testing.T) {
	setValid(t)
	t.Setenv("TEST_INVALID", "true")

	if _, err := Load[testConfig](); err == nil || !strings.Contains(err.Error(), "TEST_INVALID is set") {
		t.Fatalf("Load() error = %v, want the validation error", err)
	}
}

func TestSecretIsNeverPrinted(t *testing.T) {
	t.Parallel()
	const value = "hunter2hunter2"
	cfg := testConfig{Password: value}

	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		fmt.Fprintf(&out, verb+"\n", cfg.Password)
	}
	fmt.Fprintf(&out, "%v %+v %#v\n", cfg, cfg, &cfg)

	log := slog.New(slog.NewJSONHandler(&out, nil))
	log.Info("config", "password", cfg.Password, "config", cfg)
	slog.New(slog.NewTextHandler(&out, nil)).Info("config", "password", cfg.Password, "config", cfg)

	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	out.Write(raw)

	for _, leak := range []string{value, fmt.Sprintf("%x", value)} {
		if strings.Contains(out.String(), leak) {
			t.Errorf("secret leaked as %q in:\n%s", leak, out.String())
		}
	}
	if !strings.Contains(out.String(), redacted) {
		t.Error("output does not contain the redaction marker")
	}
}
