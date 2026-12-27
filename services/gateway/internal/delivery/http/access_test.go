package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	userv1 "github.com/homepage408/golang-microservices/gen/user/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/jwtx"
)

const (
	refreshPath = "/api/v1/auth/refresh"
	logoutPath  = "/api/v1/auth/logout"
	mePath      = "/api/v1/users/me"
	userID      = "01941f29-7c00-7000-8000-000000000001"
)

type fakeUser struct {
	userv1.UserServiceClient
	got grpcx.Identity
}

func (f *fakeUser) GetMe(ctx context.Context, _ *userv1.GetMeRequest, _ ...grpc.CallOption) (*userv1.GetMeResponse, error) {
	f.got = grpcx.IdentityFrom(ctx)
	return &userv1.GetMeResponse{
		UserId: f.got.UserID, Email: "budi@example.com", FullName: "Budi",
		CreatedAt: timestamppb.New(time.Date(2026, 12, 24, 10, 0, 0, 123, time.UTC)),
	}, nil
}

func (f fakeAuth) Refresh(_ context.Context, req *authv1.RefreshRequest, _ ...grpc.CallOption) (*authv1.RefreshResponse, error) {
	switch req.GetRefreshToken() {
	case "good":
		return &authv1.RefreshResponse{Tokens: &authv1.TokenPair{
			AccessToken: "access-2", AccessExpiresInSeconds: 900, RefreshToken: "next",
			RefreshExpiresAt: timestamppb.New(time.Now().Add(time.Hour)),
		}}, nil
	case "outage":
		return nil, apperror.Wrap(apperror.ServiceUnavailable, errors.New("down"))
	}
	return nil, apperror.New(apperror.InvalidRefreshToken)
}

func (f fakeAuth) Logout(_ context.Context, req *authv1.LogoutRequest, _ ...grpc.CallOption) (*authv1.LogoutResponse, error) {
	if req.GetRefreshToken() == "outage" {
		return nil, apperror.Wrap(apperror.ServiceUnavailable, errors.New("down"))
	}
	return &authv1.LogoutResponse{}, nil
}

func cookieOf(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	cookies := w.Result().Cookies() //nolint:bodyclose // a recorder has nothing to close
	switch len(cookies) {
	case 0:
		return nil
	case 1:
		return cookies[0]
	}
	t.Fatalf("%d cookies set", len(cookies))
	return nil
}

func requireCookie(t *testing.T, c *http.Cookie, value string, maxAge int) {
	t.Helper()
	if c == nil {
		t.Fatal("no cookie was set")
	}
	if c.Name != "refresh_token" || c.Value != value || c.Path != "/api/v1/auth" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie = %s", c.Raw)
	}
	if d := c.MaxAge - maxAge; d < -2 || d > 2 {
		t.Errorf("Max-Age = %d, want %d", c.MaxAge, maxAge)
	}
}

func TestRefreshCookie(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	cookie := func(v string) map[string]string { return map[string]string{"Cookie": "refresh_token=" + v} }

	w := f.send(t, http.MethodPost, refreshPath, "", cookie("good"))
	if want := `{"data":{"access_token":"access-2","token_type":"Bearer","expires_in":900}}`; w.Code != 200 || w.Body.String() != want {
		t.Errorf("refresh: %d %s", w.Code, w.Body)
	}
	requireCookie(t, cookieOf(t, w), "next", 3600)

	w = f.send(t, http.MethodPost, refreshPath, "", cookie("stolen"))
	requireError(t, w, apperror.InvalidRefreshToken)
	requireCookie(t, cookieOf(t, w), "", -1)

	requireError(t, f.send(t, http.MethodPost, refreshPath, "", nil), apperror.InvalidRefreshToken)
	// A token in the body is not accepted instead of the cookie.
	requireError(t, f.send(t, http.MethodPost, refreshPath, `{"refresh_token":"good"}`, nil), apperror.InvalidRefreshToken)

	for _, headers := range []map[string]string{cookie("good"), nil} {
		w = f.send(t, http.MethodPost, logoutPath, "", headers)
		if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Errorf("logout: %d %s", w.Code, w.Body)
		}
		requireCookie(t, cookieOf(t, w), "", -1)
	}

	for _, path := range []string{refreshPath, logoutPath} {
		w = f.send(t, http.MethodPost, path, "", cookie("outage"))
		requireError(t, w, apperror.ServiceUnavailable)
		if c := cookieOf(t, w); c != nil {
			t.Errorf("%s changed the cookie during an outage: %s", path, c.Raw)
		}
	}
	if logs := f.logs.String(); strings.Contains(logs, "stolen") || strings.Contains(logs, `next"`) {
		t.Errorf("a refresh token was logged: %s", logs)
	}
}

func TestOriginOfCookieRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	for _, path := range []string{refreshPath, logoutPath} {
		for o, allowed := range map[string]bool{origin: true, "": true, "https://evil.example.com": false, "null": false, origin + ".evil.com": false, "http://app.example.com": false} {
			headers := map[string]string{"Cookie": "refresh_token=good"}
			if o != "" {
				headers["Origin"] = o
			}
			w := f.send(t, http.MethodPost, path, "", headers)
			if !allowed {
				requireError(t, w, apperror.OriginNotAllowed)
			} else if w.Code >= 400 {
				t.Errorf("%s with origin %q: %d", path, o, w.Code)
			}
		}
	}
}

func TestAccessToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	token, _, err := f.signer.Sign(userID, "user")
	if err != nil {
		t.Fatal(err)
	}
	other, err := jwtx.NewSigner(f.privateKey, "k1", "iss", "other-audience", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _, err := other.Sign(userID, "user")
	if err != nil {
		t.Fatal(err)
	}

	w := f.send(t, http.MethodGet, mePath, "", map[string]string{"Authorization": "Bearer " + token, "X-User-ID": "attacker", "X-User-Role": "admin"})
	want := `{"data":{"user_id":"` + userID + `","email":"budi@example.com","full_name":"Budi","created_at":"2026-12-24T10:00:00Z"}}`
	if w.Code != 200 || w.Body.String() != want {
		t.Errorf("me: %d %s", w.Code, w.Body)
	}
	if want := (grpcx.Identity{UserID: userID, Role: "user", ClientIP: "192.0.2.1"}); f.user.got != want {
		t.Errorf("identity = %+v, want %+v", f.user.got, want)
	}

	for name, header := range map[string]string{
		"missing": "", "other scheme": "Basic " + token, "no scheme": token, "no token": "Bearer",
		"garbage": "Bearer abc", "wrong audience": "Bearer " + foreign,
	} {
		w := f.send(t, http.MethodGet, mePath, "", map[string]string{"Authorization": header})
		requireError(t, w, apperror.InvalidAccessToken)
		if w.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: WWW-Authenticate is missing", name)
		}
	}
	if strings.Contains(f.logs.String(), foreign) {
		t.Error("an access token was logged")
	}
}

func TestRequireRole(t *testing.T) {
	t.Parallel()
	for role, want := range map[string]int{"organizer": 200, "user": 403, "admin": 403, "": 403} {
		r := gin.New()
		r.GET("/", func(c *gin.Context) {
			c.Request = c.Request.WithContext(grpcx.WithIdentity(c.Request.Context(), grpcx.Identity{Role: role}))
		}, requireRole("organizer"), func(c *gin.Context) { c.Status(200) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
		if w.Code != want {
			t.Errorf("role %q: %d, want %d", role, w.Code, want)
		}
	}
}

// The fixture has no Redis, so this also covers the fallback.
func TestRateLimits(t *testing.T) {
	t.Parallel()
	login := func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error) {
		return nil, apperror.New(apperror.InvalidCredentials)
	}
	count := func(f fixture, path, body string) (allowed int) {
		for range 40 {
			w := f.send(t, http.MethodPost, path, body, nil)
			if w.Code == http.StatusTooManyRequests {
				requireError(t, w, apperror.RateLimited)
				if after := w.Header().Get("Retry-After"); after == "" || after == "0" {
					t.Errorf("%s: Retry-After = %q", path, after)
				}
				return allowed
			}
			allowed++
		}
		return allowed
	}
	f := newFixture(t, login, nil)
	if n := count(f, loginPath, `{"email":"a@example.com","password":"x"}`); n != 5 {
		t.Errorf("%d logins for one email, want 5", n)
	}
	// Changing the spelling does not help, changing the email is stopped by the
	// limit per address.
	requireError(t, f.send(t, http.MethodPost, loginPath, `{"email":" A@Example.com","password":"x"}`, nil), apperror.RateLimited)
	if n := count(f, loginPath, `{"email":"b@example.com","password":"x"}`); n != 3 {
		t.Errorf("%d more logins from one address, want 3", n)
	}
	if n := count(f, "/api/v1/auth/register", `{}`); n != 5 {
		t.Errorf("%d registrations, want 5", n)
	}
	if n := count(f, refreshPath, ""); n != 30 {
		t.Errorf("%d refreshes, want 30", n)
	}
}

func TestLoginLimitPerEmail(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(context.Context, *authv1.LoginRequest) (*authv1.LoginResponse, error) {
		return nil, apperror.New(apperror.InvalidCredentials)
	}, nil)
	attempts := func(ip string) (allowed int) {
		for range 8 {
			if f.sendFrom(t, ip, http.MethodPost, loginPath, validBody, nil).Code != http.StatusTooManyRequests {
				allowed++
			}
		}
		return allowed
	}
	started := time.Now()
	// One address must not lock out the owner of the email.
	if n := attempts("198.51.100.1"); n != 5 {
		t.Errorf("%d logins from the attacker, want 5", n)
	}
	if n := attempts("198.51.100.2"); n != 5 {
		t.Errorf("%d logins from the owner, want 5", n)
	}
	// Many addresses together still reach a limit.
	total := 10
	for i := range 8 {
		total += attempts("203.0.113." + strconv.Itoa(i+1))
	}
	// One more is allowed every two seconds, which matters on a busy machine.
	if most := 30 + int(time.Since(started)/(2*time.Second)); total < 30 || total > most {
		t.Errorf("%d logins for one email, want 30 to %d", total, most)
	}
}

func TestIPSubject(t *testing.T) {
	t.Parallel()
	for ip, want := range map[string]string{
		"192.0.2.1": "192.0.2.1", "::ffff:192.0.2.1": "192.0.2.1", "": "unknown", "x": "unknown",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64", "2001:db8:1:2::9": "2001:db8:1:2::/64",
	} {
		if got := ipSubject(ip); got != want {
			t.Errorf("ipSubject(%q) = %q, want %q", ip, got, want)
		}
	}
}
