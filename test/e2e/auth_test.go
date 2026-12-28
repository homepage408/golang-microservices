//go:build integration

// Package e2e runs the real programs and talks to them like a client does.
package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/homepage408/golang-microservices/pkg/testkit"
)

const (
	frontend  = "http://localhost:3000"
	pass      = "rahasia-uji-123"
	payKey    = "e2e-only-api-key-0123456789abcdef"
	paySecret = "e2e-only-webhook-0123456789abcdef"
)

// output collects the logs of a program, which writes while the test reads.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

type platform struct {
	url        string
	payURL     string // of the payment provider
	bin        string
	authEnv    []string
	paymentEnv []string
	pg         *testkit.Postgres
	redis      *testkit.Redis
	logs       *output
}

// start does not need Kafka to be running: only events depend on it.
func start(t *testing.T, kafkaAddr string) *platform {
	t.Helper()
	p := &platform{bin: t.TempDir(), logs: &output{}}

	for name, path := range map[string]string{
		"auth-service": "./services/auth-service/cmd", "admin": "./services/auth-service/cmd/admin",
		"user-service": "./services/user-service/cmd", "event-service": "./services/event-service/cmd",
		"booking-service": "./services/booking-service/cmd", "gateway": "./services/gateway/cmd",
		"payment-service": "./services/payment-service/cmd", "payment-admin": "./services/payment-service/cmd/admin",
		"fakepay": "./tools/fakepay",
	} {
		build := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(p.bin, name), path) //nolint:gosec // fixed arguments
		build.Dir = testkit.RepoRoot()
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, out)
		}
	}
	pg := testkit.StartPostgres(t)
	p.pg, p.redis = pg, testkit.StartRedis(t)
	for _, service := range []string{"auth", "user", "event", "booking", "payment"} {
		pg.Migrate(t, service)
	}

	private, public := testkit.NewJWTKey(t)
	authAddr, userAddr, eventAddr := testkit.FreeAddr(t), testkit.FreeAddr(t), testkit.FreeAddr(t)
	bookingAddr, paymentAddr, payAddr, httpAddr := testkit.FreeAddr(t), testkit.FreeAddr(t), testkit.FreeAddr(t), testkit.FreeAddr(t)
	p.url = "http://" + httpAddr

	common := []string{
		"ENV=local", "LOG_LEVEL=debug", "SHUTDOWN_TIMEOUT=5s",
		"REDIS_ADDR=" + p.redis.Config.Addr, "REDIS_PASSWORD=" + p.redis.Config.Password.Reveal(), "REDIS_TLS=false",
		"KAFKA_BROKERS=" + kafkaAddr, "KAFKA_TLS=false",
		"JWT_ISSUER=e2e", "JWT_AUDIENCE=e2e", "JWT_KEY_ID=k1",
		"AUTH_GRPC_ADDR=" + authAddr, "USER_GRPC_ADDR=" + userAddr, "EVENT_GRPC_ADDR=" + eventAddr,
		"BOOKING_GRPC_ADDR=" + bookingAddr, "BOOKING_EXPIRY_INTERVAL=1s",
		"PAYMENT_GRPC_ADDR=" + paymentAddr,
	}
	paySecrets := []string{"PAYMENT_API_KEY=" + payKey, "PAYMENT_WEBHOOK_SECRET=" + paySecret}
	env := func(extra ...string) []string { return append(append([]string{}, common...), extra...) }
	db := func(service string) []string {
		cfg := pg.Config(service, testkit.App)
		return []string{
			"DB_HOST=" + cfg.Host, "DB_PORT=" + strconv.Itoa(int(cfg.Port)), "DB_NAME=" + cfg.Name,
			"DB_USER=" + cfg.User, "DB_PASSWORD=" + cfg.Password.Reveal(), "DB_SSLMODE=disable", "DB_MIN_CONNS=0",
		}
	}
	p.authEnv = env(append(db("auth"), "GRPC_ADDR="+authAddr, "JWT_PRIVATE_KEY_BASE64="+private)...)
	p.run(t, "auth-service", p.authEnv)
	p.run(t, "user-service", env(append(db("user"), "GRPC_ADDR="+userAddr)...))
	p.run(t, "event-service", env(append(db("event"), "GRPC_ADDR="+eventAddr)...))
	p.run(t, "booking-service", env(append(db("booking"), "GRPC_ADDR="+bookingAddr)...))
	p.payURL = "http://" + payAddr
	p.paymentEnv = env(append(append(db("payment"), paySecrets...), "GRPC_ADDR="+paymentAddr, "PAYMENT_PROVIDER=fake",
		"PAYMENT_BASE_URL="+p.payURL, "PAYMENT_CHECKOUT_HOSTS="+payAddr)...)
	p.run(t, "payment-service", p.paymentEnv)
	p.run(t, "fakepay", env(append(paySecrets, "FAKEPAY_ADDR="+payAddr, "FAKEPAY_WEBHOOK_URL="+p.url+"/api/v1/webhooks/payments/fake")...))
	p.run(t, "gateway", env("HTTP_ADDR="+httpAddr, "JWT_PUBLIC_KEY_BASE64="+public, "COOKIE_SECURE=false",
		"CORS_ALLOWED_ORIGINS="+frontend, "TRUSTED_PROXIES=127.0.0.1"))

	deadline := time.Now().Add(20 * time.Second)
	for {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, p.url+"/readyz", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			// The status is already 200 when only one service is up.
			var ready struct {
				Data struct{ Services map[string]string }
			}
			err = json.NewDecoder(resp.Body).Decode(&ready)
			_ = resp.Body.Close()
			up := ready.Data.Services
			if err == nil && len(up) == 5 && !slices.Contains(slices.Collect(maps.Values(up)), "down") {
				return p
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the platform did not become ready: %v\n%s", err, p.logs)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// run starts a program with nothing but env, and stops it after the test.
func (p *platform) run(t *testing.T, name string, env []string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(p.bin, name)) //nolint:gosec,noctx // built above, stopped below
	cmd.Env, cmd.Stdout, cmd.Stderr = env, p.logs, p.logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		kill := time.AfterFunc(15*time.Second, func() { _ = cmd.Process.Kill() })
		defer kill.Stop()
		if err := cmd.Wait(); err != nil {
			t.Errorf("%s did not stop cleanly: %v\n%s", name, err, p.logs)
		}
	})
}

// browser keeps cookies, and has its own IP address so that the rate limits of
// the scenarios do not add up.
type browser struct {
	p      *platform
	client *http.Client
	ip     string
	origin string
	access string
	key    string // Idempotency-Key, sent when it is not empty
}

func (p *platform) browser(t *testing.T, ip string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{p: p, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}, ip: ip, origin: frontend}
}

type reply struct {
	status int
	header http.Header
	Data   map[string]any
	Error  struct{ Code string }
}

func (b *browser) send(t *testing.T, method, path, body string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, b.p.url+"/api/v1"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Forwarded-For", b.ip)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.origin != "" {
		req.Header.Set("Origin", b.origin)
	}
	if b.access != "" {
		req.Header.Set("Authorization", "Bearer "+b.access)
	}
	if b.key != "" {
		req.Header.Set("Idempotency-Key", b.key)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	r := reply{status: resp.StatusCode, header: resp.Header}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("%s %s: %v in %s", method, path, err, raw)
		}
	}
	if token, ok := r.Data["access_token"].(string); ok {
		b.access = token
	}
	return r
}

func (b *browser) expect(t *testing.T, method, path, body string, status int, code string) reply {
	t.Helper()
	r := b.send(t, method, path, body)
	if r.status != status || r.Error.Code != code {
		t.Fatalf("%s %s: %d %q, want %d %q", method, path, r.status, r.Error.Code, status, code)
	}
	return r
}

func (b *browser) signUp(t *testing.T, email string) {
	t.Helper()
	b.expect(t, "POST", "/auth/register", `{"email":"`+email+`","password":"`+pass+`","full_name":"Budi"}`, 201, "")
	b.logIn(t, email)
}

func (b *browser) logIn(t *testing.T, email string) {
	t.Helper()
	b.expect(t, "POST", "/auth/login", `{"email":"`+email+`","password":"`+pass+`"}`, 200, "")
}

// cookie returns the refresh token that the browser would send to path.
func (b *browser) cookie(t *testing.T, path string) string {
	t.Helper()
	u, err := url.Parse(b.p.url + "/api/v1" + path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range b.client.Jar.Cookies(u) {
		if c.Name == "refresh_token" {
			return c.Value
		}
	}
	return ""
}

func (b *browser) setCookie(t *testing.T, token string) {
	t.Helper()
	u, err := url.Parse(b.p.url + "/api/v1/auth/refresh")
	if err != nil {
		t.Fatal(err)
	}
	b.client.Jar.SetCookies(u, []*http.Cookie{{Name: "refresh_token", Value: token, Path: "/api/v1/auth"}}) //nolint:gosec // plain HTTP on localhost
}

func decode(t *testing.T, segment string) (claims map[string]any) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func TestAuth(t *testing.T) {
	t.Parallel()
	p := start(t, "127.0.0.1:1") // nothing listens there
	var secrets []string         // must never show up in the logs

	t.Run("a new user sees the profile at once", func(t *testing.T) {
		b := p.browser(t, "198.51.100.1")
		b.expect(t, "GET", "/users/me", "", 401, "INVALID_ACCESS_TOKEN")
		b.signUp(t, "budi@example.com")
		for range 2 { // from auth-service, then from the cache
			me := b.expect(t, "GET", "/users/me", "", 200, "")
			if me.Data["email"] != "budi@example.com" || me.Data["full_name"] != "Budi" {
				t.Errorf("profile = %v", me.Data)
			}
		}
		b.expect(t, "POST", "/auth/register", `{"email":"BUDI@example.com","password":"`+pass+`","full_name":"B"}`, 409, "EMAIL_ALREADY_REGISTERED")
		b.expect(t, "POST", "/auth/login", `{"email":"budi@example.com","password":"password-yang-salah"}`, 401, "INVALID_CREDENTIALS")
		secrets = append(secrets, b.access, b.cookie(t, "/auth/refresh"))
	})

	t.Run("refresh, reuse and logout", func(t *testing.T) {
		b := p.browser(t, "198.51.100.2")
		b.signUp(t, "siti@example.com")
		first := b.cookie(t, "/auth/refresh")
		if first == "" || b.cookie(t, "/auth/logout") != first || b.cookie(t, "/users/me") != "" {
			t.Fatal("the cookie must be sent to /auth/refresh and /auth/logout, and nowhere else")
		}
		b.expect(t, "POST", "/auth/refresh", "", 200, "")
		second := b.cookie(t, "/auth/refresh")
		if second == first {
			t.Fatal("the refresh token did not change")
		}

		thief := p.browser(t, "198.51.100.3")
		thief.setCookie(t, first)
		thief.expect(t, "POST", "/auth/refresh", "", 401, "INVALID_REFRESH_TOKEN")
		if thief.cookie(t, "/auth/refresh") != "" {
			t.Error("the useless cookie was not removed")
		}
		b.expect(t, "POST", "/auth/refresh", "", 401, "INVALID_REFRESH_TOKEN")

		b.logIn(t, "siti@example.com")
		last := b.cookie(t, "/auth/logout")
		b.origin = "https://evil.example.com"
		b.expect(t, "POST", "/auth/logout", "", 403, "ORIGIN_NOT_ALLOWED")
		b.expect(t, "POST", "/auth/refresh", "", 403, "ORIGIN_NOT_ALLOWED")
		b.origin = frontend
		b.expect(t, "POST", "/auth/logout", "", 204, "")
		if b.cookie(t, "/auth/logout") != "" {
			t.Error("the cookie survived the logout")
		}
		b.expect(t, "POST", "/auth/logout", "", 204, "")
		b.setCookie(t, last)
		b.expect(t, "POST", "/auth/refresh", "", 401, "INVALID_REFRESH_TOKEN")
		secrets = append(secrets, first, second, last, b.access)
	})

	t.Run("organizer role", func(t *testing.T) {
		b := p.browser(t, "198.51.100.4")
		b.signUp(t, "eo@example.com")
		userID, _ := b.expect(t, "GET", "/users/me", "", 200, "").Data["user_id"].(string)
		grant := func(answer string) (string, error) {
			admin := exec.CommandContext(t.Context(), filepath.Join(p.bin, "admin"), "grant-organizer", "EO@example.com") //nolint:gosec // built above
			admin.Env = append([]string{"USER=somebody-else"}, p.authEnv...)
			admin.Stdin = strings.NewReader(answer)
			out, err := admin.CombinedOutput()
			return string(out), err
		}
		for _, answer := range []string{"", "no\n"} {
			if out, err := grant(answer); err == nil || userID == "" || !strings.Contains(out, userID) || !strings.Contains(out, "nothing was changed") {
				t.Fatalf("admin after %q: %v\n%s", answer, err, out)
			}
		}
		// Only works when the attempts above really changed nothing.
		if out, err := grant("yes\n"); err != nil || !strings.Contains(out, "role changed") || strings.Contains(out, "somebody-else") {
			t.Fatalf("admin: %v\n%s", err, out)
		}
		b.expect(t, "POST", "/auth/refresh", "", 200, "")
		payload := strings.Split(b.access, ".")[1]
		if claims := decode(t, payload); claims["role"] != "organizer" {
			t.Errorf("claims = %v", claims)
		}
	})

	t.Run("limits hold without Redis", func(t *testing.T) {
		p.redis.Stop(t)
		b := p.browser(t, "198.51.100.5")
		b.logIn(t, "budi@example.com")
		b.expect(t, "GET", "/users/me", "", 200, "")
		const wrong = `{"email":"tidak-ada@example.com","password":"password-yang-salah"}`
		for range 5 {
			b.expect(t, "POST", "/auth/login", wrong, 401, "INVALID_CREDENTIALS")
		}
		if r := b.expect(t, "POST", "/auth/login", wrong, 429, "RATE_LIMITED"); r.header.Get("Retry-After") == "" {
			t.Error("Retry-After is missing")
		}
	})

	t.Run("logs hold no secrets", func(t *testing.T) {
		logs := p.logs.String()
		if !strings.Contains(logs, "refresh_token_reuse") {
			t.Error("the reuse was not logged")
		}
		for _, secret := range append(secrets, pass, "password-yang-salah", "@example.com") {
			if secret == "" || strings.Contains(logs, secret) {
				t.Errorf("the logs contain %q", secret)
			}
		}
	})
}
