package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/jwtx"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/pkg/requestid"
	"github.com/homepage408/golang-microservices/pkg/testkit"
	"github.com/homepage408/golang-microservices/services/gateway/internal/ratelimit"
)

const (
	loginPath = "/api/v1/auth/login"
	validBody = `{"email":"budi@example.com","password":"do-not-log-me"}`
	origin    = "https://app.example.com"
)

type fakeAuth struct {
	authv1.AuthServiceClient
	login func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error)
}

func (f fakeAuth) Login(ctx context.Context, req *authv1.LoginRequest, _ ...grpc.CallOption) (*authv1.LoginResponse, error) {
	return f.login(ctx, req)
}

// fakeConn only answers health checks.
type fakeConn struct {
	grpc.ClientConnInterface
	healthy bool
}

func (f fakeConn) Invoke(_ context.Context, _ string, _, reply any, _ ...grpc.CallOption) error {
	if !f.healthy {
		return status.Error(codes.Unavailable, "down")
	}
	reply.(*healthpb.HealthCheckResponse).Status = healthpb.HealthCheckResponse_SERVING
	return nil
}

type fixture struct {
	router     *gin.Engine
	logs       *bytes.Buffer
	readiness  *Readiness
	user       *fakeUser
	event      *fakeEvent
	booking    *fakeBooking
	payment    *fakePayment
	signer     *jwtx.Signer
	privateKey string
}

func (f fakeAuth) Register(context.Context, *authv1.RegisterRequest, ...grpc.CallOption) (*authv1.RegisterResponse, error) {
	return &authv1.RegisterResponse{UserId: userID, Email: "budi@example.com", FullName: "Budi"}, nil
}

func newFixture(t *testing.T, login func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error), services map[string]grpc.ClientConnInterface) fixture {
	t.Helper()
	logs := &bytes.Buffer{}
	readiness := NewReadiness(services)
	private, public := testkit.NewJWTKey(t)
	signer, err := jwtx.NewSigner(private, "k1", "iss", "aud", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := jwtx.NewVerifier(map[string]string{"k1": public}, "iss", "aud")
	if err != nil {
		t.Fatal(err)
	}
	// Nothing listens there, so the limits are kept in memory.
	noRedis := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = noRedis.Close() })
	user, event, booking, payment := &fakeUser{}, &fakeEvent{}, &fakeBooking{}, &fakePayment{}
	log := logger.New(logs, slog.LevelDebug, "gateway", "local")
	router, err := NewRouter(Options{
		Log: log, AllowedOrigins: []string{origin},
		Auth: fakeAuth{login: login}, User: user, Event: event, Booking: booking, Payment: payment, Readiness: readiness,
		Verifier: verifier, Limiter: ratelimit.New(noRedis, log),
		Cookies: CookieOptions{Secure: true, SameSite: http.SameSiteLaxMode},
	})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{router, logs, readiness, user, event, booking, payment, signer, private}
}

func (f fixture) send(t *testing.T, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return f.sendFrom(t, "192.0.2.1", method, path, body, headers)
}

func (f fixture) sendFrom(t *testing.T, ip, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.RemoteAddr = ip + ":1234"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func requireError(t *testing.T, w *httptest.ResponseRecorder, code apperror.Code) errorBody {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("body is not the standard error: %v: %s", err, w.Body)
	}
	if resp.Error.Code != code || w.Code != code.HTTPStatus() {
		t.Errorf("got %d %s, want %d %s", w.Code, resp.Error.Code, code.HTTPStatus(), code)
	}
	if resp.Error.Message == "" || resp.Error.RequestID == "" || resp.Error.RequestID != w.Header().Get(requestIDHeader) {
		t.Errorf("incomplete error: %s", w.Body)
	}
	return resp.Error
}

func TestLoginForwardsTheRequest(t *testing.T) {
	t.Parallel()
	var gotCtx context.Context
	var gotReq *authv1.LoginRequest
	f := newFixture(t, func(ctx context.Context, req *authv1.LoginRequest) (*authv1.LoginResponse, error) {
		gotCtx, gotReq = ctx, req
		return &authv1.LoginResponse{Tokens: &authv1.TokenPair{
			AccessToken: "access", AccessExpiresInSeconds: 900, RefreshToken: "refresh-secret",
			RefreshExpiresAt: timestamppb.New(time.Now().Add(7 * 24 * time.Hour)),
		}}, nil
	}, nil)

	w := f.send(t, http.MethodPost, loginPath, validBody, map[string]string{
		"X-Request-ID": "client-id-1",
		// None of these may be trusted.
		"X-User-ID": "attacker", "X-User-Role": "admin", "X-Client-IP": "10.0.0.1", "X-Forwarded-For": "10.0.0.1",
		"Grpc-Metadata-X-User-Id": "attacker",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if want := `{"data":{"access_token":"access","token_type":"Bearer","expires_in":900}}`; w.Body.String() != want {
		t.Errorf("body = %s, want %s", w.Body, want)
	}
	requireCookie(t, cookieOf(t, w), "refresh-secret", 7*24*3600)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("tokens may be cached")
	}
	if gotReq.GetEmail() != "budi@example.com" || gotReq.GetPassword() != "do-not-log-me" {
		t.Errorf("request = %v", gotReq)
	}
	// httptest sends requests from 192.0.2.1.
	if got, want := grpcx.IdentityFrom(gotCtx), (grpcx.Identity{ClientIP: "192.0.2.1"}); got != want {
		t.Errorf("identity = %+v, want %+v", got, want)
	}
	if got := requestid.FromContext(gotCtx); got != "client-id-1" || w.Header().Get("X-Request-ID") != got {
		t.Errorf("request ID = %q, response has %q", got, w.Header().Get("X-Request-ID"))
	}
	logs := f.logs.String()
	if !strings.Contains(logs, `"request_id":"client-id-1"`) || !strings.Contains(logs, `"route":"`+loginPath+`"`) {
		t.Errorf("incomplete access log: %s", logs)
	}
	for _, secret := range []string{"do-not-log-me", "refresh-secret", "budi@example.com"} {
		if strings.Contains(logs, secret) {
			t.Errorf("%q was logged", secret)
		}
	}
}

func TestInvalidRequestIDIsReplaced(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	const fake = `x","level":"ERROR`
	w := f.send(t, http.MethodGet, healthPath, "", map[string]string{"X-Request-ID": fake})
	if got := w.Header().Get("X-Request-ID"); got == "" || got == fake {
		t.Errorf("request ID = %q", got)
	}
}

func TestErrorResponses(t *testing.T) {
	t.Parallel()
	const secret = "pq: relation users does not exist"
	fail := func(err error) func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error) {
		return func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error) { return nil, err }
	}
	for _, tt := range []struct {
		name   string
		login  func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error)
		method string
		path   string
		want   apperror.Code
	}{
		{"wrong password", fail(apperror.Wrap(apperror.InvalidCredentials, errors.New(secret))), "POST", loginPath, apperror.InvalidCredentials},
		{"service down", fail(apperror.FromStatus(status.Error(codes.Unavailable, secret))), "POST", loginPath, apperror.ServiceUnavailable},
		{"service slow", fail(apperror.FromStatus(status.Error(codes.DeadlineExceeded, secret))), "POST", loginPath, apperror.UpstreamTimeout},
		{"not implemented", fail(apperror.FromStatus(status.Error(codes.Unimplemented, secret))), "POST", loginPath, apperror.Internal},
		{"unexpected", fail(errors.New(secret)), "POST", loginPath, apperror.Internal},
		{"panic", func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error) { panic(secret) }, "POST", loginPath, apperror.Internal},
		{"unknown path", nil, "GET", "/api/v1/nope", apperror.NotFound},
		{"trailing slash", nil, "POST", loginPath + "/", apperror.NotFound},
		{"wrong method", nil, "GET", loginPath, apperror.MethodNotAllowed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tt.login, nil)
			w := f.send(t, tt.method, tt.path, validBody, nil)
			requireError(t, w, tt.want)
			if strings.Contains(w.Body.String(), secret) {
				t.Errorf("internal detail in the response: %s", w.Body)
			}
			if tt.login != nil && !strings.Contains(f.logs.String(), secret) {
				t.Errorf("cause is missing in the log: %s", f.logs)
			}
			// The server keeps working.
			if w := f.send(t, http.MethodGet, healthPath, "", nil); w.Code != http.StatusOK {
				t.Errorf("healthz = %d", w.Code)
			}
		})
	}
}

func TestInvalidBodies(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error) {
		t.Error("an invalid body reached the service")
		return nil, errors.New("unexpected")
	}, nil)
	json := map[string]string{"Content-Type": "application/json"}
	for _, tt := range []struct {
		name, body string
		headers    map[string]string
		want       errorDetail
	}{
		{"empty", "", json, errorDetail{"body", "malformed"}},
		{"not JSON", "{", json, errorDetail{"body", "malformed"}},
		{"wrong type", `{"email":1}`, json, errorDetail{"body", "malformed"}},
		{"unknown field", `{"email":"a","password":"b","role":"admin"}`, json, errorDetail{"body", "malformed"}},
		{"two values", validBody + validBody, json, errorDetail{"body", "malformed"}},
		{"too large", `{"email":"` + strings.Repeat("a", maxBodyBytes) + `"}`, json, errorDetail{"body", "too_large"}},
		{"form", "email=a", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, errorDetail{"Content-Type", "must_be_json"}},
	} {
		got := requireError(t, f.send(t, http.MethodPost, loginPath, tt.body, tt.headers), apperror.ValidationFailed)
		if len(got.Details) != 1 || got.Details[0] != tt.want {
			t.Errorf("%s: details = %v, want %v", tt.name, got.Details, tt.want)
		}
	}
}

func TestReadiness(t *testing.T) {
	t.Parallel()
	up, down := fakeConn{healthy: true}, fakeConn{}
	for _, tt := range []struct {
		name     string
		services map[string]grpc.ClientConnInterface
		draining bool
		status   int
		body     string
	}{
		{"all up", map[string]grpc.ClientConnInterface{"auth": up, "user": up}, false, 200, `{"data":{"services":{"auth":"up","user":"up"},"status":"ready"}}`},
		{"one down", map[string]grpc.ClientConnInterface{"auth": down, "user": up}, false, 200, `{"data":{"services":{"auth":"down","user":"up"},"status":"ready"}}`},
		{"all down", map[string]grpc.ClientConnInterface{"auth": down, "user": down}, false, 503, `{"data":{"services":{"auth":"down","user":"down"},"status":"not_ready"}}`},
		{"shutting down", map[string]grpc.ClientConnInterface{"auth": up}, true, 503, `{"data":{"services":{"auth":"up"},"status":"not_ready"}}`},
	} {
		f := newFixture(t, nil, tt.services)
		f.readiness.draining.Store(tt.draining)
		w := f.send(t, http.MethodGet, readyPath, "", nil)
		if w.Code != tt.status || w.Body.String() != tt.body {
			t.Errorf("%s: got %d %s, want %d %s", tt.name, w.Code, w.Body, tt.status, tt.body)
		}
	}
}

func TestCORS(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	for _, tt := range []struct {
		name, method, origin, allowed string
		status                        int
	}{
		{"allowed", http.MethodGet, origin, origin, 200},
		{"allowed preflight", http.MethodOptions, origin, origin, 204},
		{"other origin", http.MethodGet, "https://evil.example.com", "", 200},
		{"other preflight", http.MethodOptions, "https://evil.example.com", "", 204},
		{"similar origin", http.MethodGet, origin + ".evil.com", "", 200},
		{"no origin", http.MethodGet, "", "", 200},
	} {
		headers := map[string]string{"Origin": tt.origin}
		if tt.method == http.MethodOptions {
			headers["Access-Control-Request-Method"] = http.MethodPost
		}
		w := f.send(t, tt.method, healthPath, "", headers)
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != tt.allowed || w.Code != tt.status {
			t.Errorf("%s: got %d %q, want %d %q", tt.name, w.Code, got, tt.status, tt.allowed)
		}
		if w.Header().Get("Vary") != "Origin" {
			t.Errorf("%s: Vary is missing", tt.name)
		}
	}
}
