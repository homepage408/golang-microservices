//go:build integration

package usecase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/jwtx"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/pkg/requestid"
	"github.com/homepage408/golang-microservices/pkg/testkit"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/infrastructure/password"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/usecase"
)

const pass = "rahasia-uji-123"

var (
	cheap    = password.Params{MemoryKiB: 64, Iterations: 1, Parallelism: 1}
	settings = usecase.Settings{TokenTTL: 7 * 24 * time.Hour, FamilyTTL: 30 * 24 * time.Hour}
)

type fixture struct {
	auth     *usecase.Auth
	db       *pgxpool.Pool
	verifier *jwtx.Verifier
	logs     *lockedBuffer
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (f *fixture) newAuth(t *testing.T, params password.Params) (*usecase.Auth, *jwtx.Verifier) {
	t.Helper()
	private, public := testkit.NewJWTKey(t)
	signer, err := jwtx.NewSigner(private, "k1", "iss", "aud", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := jwtx.NewVerifier(map[string]string{"k1": public}, "iss", "aud")
	if err != nil {
		t.Fatal(err)
	}
	auth := usecase.New(repository.NewUsers(f.db), repository.NewSessions(f.db), password.New(params, 8), signer, settings,
		logger.New(f.logs, slog.LevelDebug, "auth-service", "local"))
	return auth, verifier
}

// TestAuth shares one database; every subtest uses its own user.
func TestAuth(t *testing.T) {
	t.Parallel()
	pg := testkit.StartPostgres(t)
	pg.Migrate(t, "auth")
	f := &fixture{db: pg.Open(t, "auth"), logs: &lockedBuffer{}}
	f.auth, f.verifier = f.newAuth(t, cheap)

	t.Run("register", f.register)
	t.Run("register the same email at once", f.registerConcurrently)
	t.Run("login", f.login)
	t.Run("old hash is renewed", f.renewHash)
	t.Run("rotation", f.rotation)
	t.Run("reuse ends the session", f.reuse)
	t.Run("concurrent refresh", f.concurrentRefresh)
	t.Run("logout during refresh", f.logoutRace)
	t.Run("session has a maximum age", f.maximumAge)
	t.Run("expired token", f.expired)
	t.Run("disabled user", f.disabled)
	t.Run("logout", f.logout)
	t.Run("role change", f.roleChange)
	t.Run("old sessions are deleted", f.cleanup)
	t.Run("logs hold no secrets", func(t *testing.T) {
		if logs := f.logs.String(); strings.Contains(logs, pass) || strings.Contains(logs, "@example.com") || !strings.Contains(logs, "refresh_token_reuse") {
			t.Errorf("unexpected log content: %s", logs)
		}
	})
}

func (f *fixture) newUser(t *testing.T) domain.User {
	t.Helper()
	name := strings.NewReplacer("/", "-", " ", "-").Replace(strings.ToLower(t.Name()))
	user, err := f.auth.Register(t.Context(), name+"@example.com", pass, "Budi")
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func (f *fixture) newSession(t *testing.T) (domain.User, usecase.Tokens) {
	t.Helper()
	user := f.newUser(t)
	tokens, err := f.auth.Login(t.Context(), user.Email, pass)
	if err != nil {
		t.Fatal(err)
	}
	return user, tokens
}

func (f *fixture) cleanup(t *testing.T) {
	user, first := f.newSession(t)
	if _, err := f.auth.Refresh(t.Context(), first.Refresh); err != nil {
		t.Fatal(err)
	}
	if _, err := f.auth.Login(t.Context(), user.Email, pass); err != nil {
		t.Fatal(err)
	}
	// The first session has two tokens and ended long ago, the second one ended
	// less than 7 days ago.
	age := func(where, ago string) {
		t.Helper()
		if _, err := f.db.Exec(t.Context(), `
			UPDATE refresh_tokens SET expires_at = now() - $2::interval, family_expires_at = now() - $2::interval
			 WHERE user_id = $1 AND family_id `+where+` (SELECT family_id FROM refresh_tokens WHERE is_revoked AND user_id = $1)`,
			user.ID, ago); err != nil {
			t.Fatal(err)
		}
	}
	age("IN", "7 days 1 hour")
	age("NOT IN", "6 days 23 hours")

	others := query[int](t, f, `SELECT count(*) FROM refresh_tokens WHERE user_id <> $1`, user.ID)
	for i, want := range []int64{2, 0} {
		if n, err := repository.NewSessions(f.db).DeleteExpired(t.Context(), 1); err != nil || n != want {
			t.Errorf("call %d: removed %d tokens, %v, want %d", i, n, err, want)
		}
	}
	if n := query[int](t, f, `SELECT count(*) FROM refresh_tokens WHERE user_id = $1`, user.ID); n != 1 {
		t.Errorf("%d tokens left, want 1", n)
	}
	if n := query[int](t, f, `SELECT count(*) FROM refresh_tokens WHERE user_id <> $1`, user.ID); n != others {
		t.Errorf("sessions of others: %d, want %d", n, others)
	}
}

// query reads one value over a separate connection, so it only sees committed
// data.
func query[T any](t *testing.T, f *fixture, sql string, args ...any) T {
	t.Helper()
	var v T
	if err := f.db.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) activeTokens(t *testing.T, userID string) int {
	t.Helper()
	return query[int](t, f, `SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND NOT is_revoked`, userID)
}

func requireCode(t *testing.T, err error, want apperror.Code) {
	t.Helper()
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Code != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

func (f *fixture) register(t *testing.T) {
	ctx := requestid.NewContext(t.Context(), "req-register")
	user, err := f.auth.Register(ctx, "  Siti@Example.com ", pass, " Siti ")
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "siti@example.com" || user.FullName != "Siti" || user.Role != domain.RoleUser || !user.Active {
		t.Errorf("user = %+v", user)
	}
	if strings.Contains(user.PasswordHash, pass) || !strings.HasPrefix(user.PasswordHash, "$argon2id$") {
		t.Error("the password is not hashed")
	}

	var payload map[string]string
	raw := query[[]byte](t, f, `SELECT payload FROM outbox_events WHERE message_key = $1 AND topic = 'user.registered' AND request_id = 'req-register'`, user.ID)
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["userId"] != user.ID || payload["email"] != user.Email || payload["fullName"] != "Siti" || payload["eventId"] == "" || payload["occurredAt"] == "" {
		t.Errorf("event = %v", payload)
	}

	_, err = f.auth.Register(ctx, "SITI@example.com", pass, "Siti")
	requireCode(t, err, apperror.EmailAlreadyRegistered)
	_, err = f.auth.Register(ctx, "bukan-email", "pendek", "")
	requireCode(t, err, apperror.ValidationFailed)
	if got := len(apperror.From(err).Fields); got != 3 {
		t.Errorf("%d invalid fields reported, want 3", got)
	}
}

func (f *fixture) registerConcurrently(t *testing.T) {
	var created, taken int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			email := "bersamaan@example.com"
			if i%2 == 0 {
				email = strings.ToUpper(email)
			}
			_, err := f.auth.Register(context.Background(), email, pass, "Budi")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				created++
			case apperror.From(err).Code == apperror.EmailAlreadyRegistered:
				taken++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	events := query[int](t, f, `SELECT count(*) FROM outbox_events WHERE payload->>'email' = 'bersamaan@example.com'`)
	if created != 1 || taken != 9 || events != 1 {
		t.Errorf("created %d, taken %d, events %d", created, taken, events)
	}
}

func (f *fixture) login(t *testing.T) {
	user, tokens := f.newSession(t)
	got, err := f.verifier.Verify(tokens.Access)
	if err != nil || got != (jwtx.User{ID: user.ID, Role: "user"}) {
		t.Errorf("access token = %+v, %v", got, err)
	}
	if d := time.Until(tokens.RefreshExpiresAt); d < 167*time.Hour || d > 169*time.Hour {
		t.Errorf("refresh token expires in %s, want 7 days", d)
	}
	if n := query[int](t, f, `SELECT count(*) FROM refresh_tokens WHERE position($1 in encode(token_hash, 'escape')) > 0`, tokens.Refresh); n != 0 {
		t.Error("the refresh token is stored in plain text")
	}

	_, wrong := f.auth.Login(t.Context(), user.Email, "password-yang-salah")
	_, unknown := f.auth.Login(t.Context(), "tidak-ada@example.com", pass)
	requireCode(t, wrong, apperror.InvalidCredentials)
	requireCode(t, unknown, apperror.InvalidCredentials)
	if wrong.Error() != unknown.Error() {
		t.Error("the answers reveal which emails exist")
	}
}

func (f *fixture) renewHash(t *testing.T) {
	user := f.newUser(t)
	stronger, _ := f.newAuth(t, password.DefaultParams)
	for range 2 {
		if _, err := stronger.Login(t.Context(), user.Email, pass); err != nil {
			t.Fatal(err)
		}
	}
	if hash := query[string](t, f, `SELECT password_hash FROM users WHERE id = $1`, user.ID); !strings.Contains(hash, "m=19456,t=2,p=1") {
		t.Errorf("hash = %s", hash)
	}
}

func (f *fixture) rotation(t *testing.T) {
	user, first := f.newSession(t)
	second, err := f.auth.Refresh(t.Context(), first.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	if second.Refresh == first.Refresh || second.Access == first.Access {
		t.Error("the tokens did not change")
	}
	if ok := query[bool](t, f, `
		SELECT count(*) = 2 AND count(DISTINCT old.family_id) = 1 FROM refresh_tokens old
		 WHERE old.user_id = $1 AND (NOT old.is_revoked OR old.revoked_reason = 'rotated' AND old.replaced_by =
		       (SELECT id FROM refresh_tokens WHERE user_id = $1 AND NOT is_revoked))`, user.ID); !ok {
		t.Error("the old token does not point to the new one")
	}
	if _, err := f.auth.Refresh(t.Context(), second.Refresh); err != nil {
		t.Errorf("second rotation: %v", err)
	}
}

func (f *fixture) reuse(t *testing.T) {
	user, first := f.newSession(t)
	other, err := f.auth.Login(t.Context(), user.Email, pass) // another device
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.auth.Refresh(t.Context(), first.Refresh)
	if err != nil {
		t.Fatal(err)
	}

	_, err = f.auth.Refresh(t.Context(), first.Refresh)
	requireCode(t, err, apperror.InvalidRefreshToken)
	if n := query[int](t, f, `SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_reason = 'reuse_detected'`, user.ID); n != 1 {
		t.Fatalf("%d tokens revoked because of reuse, want 1: the revocation was not committed", n)
	}
	_, err = f.auth.Refresh(t.Context(), second.Refresh)
	requireCode(t, err, apperror.InvalidRefreshToken)
	if _, err := f.auth.Refresh(t.Context(), other.Refresh); err != nil {
		t.Errorf("the session on another device ended too: %v", err)
	}
}

func (f *fixture) concurrentRefresh(t *testing.T) {
	user, tokens := f.newSession(t)
	var ok int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			_, err := f.auth.Refresh(context.Background(), tokens.Refresh)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ok++
			} else if apperror.From(err).Code != apperror.InvalidRefreshToken {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	if active := f.activeTokens(t, user.ID); ok != 1 || active != 0 {
		t.Errorf("%d refreshes succeeded and %d tokens are active, want 1 and 0", ok, active)
	}
}

func (f *fixture) logoutRace(t *testing.T) {
	user := f.newUser(t)
	for range 20 {
		tokens, err := f.auth.Login(t.Context(), user.Email, pass)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() { _, _ = f.auth.Refresh(context.Background(), tokens.Refresh) })
		wg.Go(func() {
			if err := f.auth.Logout(context.Background(), tokens.Refresh); err != nil {
				t.Errorf("logout: %v", err)
			}
		})
		wg.Wait()
	}
	if active := f.activeTokens(t, user.ID); active != 0 {
		t.Errorf("%d tokens survived a logout", active)
	}
}

func (f *fixture) maximumAge(t *testing.T) {
	user, tokens := f.newSession(t)
	if _, err := f.db.Exec(t.Context(), `
		UPDATE refresh_tokens SET family_expires_at = now() + interval '1 hour', expires_at = now() + interval '1 hour'
		 WHERE user_id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	next, err := f.auth.Refresh(t.Context(), tokens.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(next.RefreshExpiresAt); d > time.Hour+time.Minute {
		t.Errorf("the new token lives for %s, longer than the session", d)
	}
}

func (f *fixture) expired(t *testing.T) {
	user, tokens := f.newSession(t)
	if _, err := f.db.Exec(t.Context(), `UPDATE refresh_tokens SET expires_at = now() - interval '1 second' WHERE user_id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	_, err := f.auth.Refresh(t.Context(), tokens.Refresh)
	requireCode(t, err, apperror.InvalidRefreshToken)
	if n := query[int](t, f, `SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_reason = 'reuse_detected'`, user.ID); n != 0 {
		t.Error("an expired token counts as reuse")
	}
	for _, token := range []string{"", "abc", strings.Repeat("A", 43), strings.Repeat("A", 100_000)} {
		_, err := f.auth.Refresh(t.Context(), token)
		requireCode(t, err, apperror.InvalidRefreshToken)
	}
}

func (f *fixture) disabled(t *testing.T) {
	user, tokens := f.newSession(t)
	if _, err := f.db.Exec(t.Context(), `UPDATE users SET status = 'disabled' WHERE id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	_, err := f.auth.Login(t.Context(), user.Email, pass)
	requireCode(t, err, apperror.InvalidCredentials)
	_, err = f.auth.Refresh(t.Context(), tokens.Refresh)
	requireCode(t, err, apperror.InvalidRefreshToken)
	if active := f.activeTokens(t, user.ID); active != 0 {
		t.Errorf("%d tokens of a disabled user are active", active)
	}
}

func (f *fixture) logout(t *testing.T) {
	user, first := f.newSession(t)
	second, err := f.auth.Refresh(t.Context(), first.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{second.Refresh, second.Refresh, "", "abc", strings.Repeat("A", 43)} {
		if err := f.auth.Logout(t.Context(), token); err != nil {
			t.Errorf("Logout(%q): %v", token, err)
		}
	}
	if active := f.activeTokens(t, user.ID); active != 0 {
		t.Errorf("%d tokens are active after logout", active)
	}
	_, err = f.auth.Refresh(t.Context(), second.Refresh)
	requireCode(t, err, apperror.InvalidRefreshToken)
}

func (f *fixture) roleChange(t *testing.T) {
	user, tokens := f.newSession(t)
	users := repository.NewUsers(f.db)
	const operator = "siti (uid 1000)"
	if err := users.ChangeRole(t.Context(), user.ID, domain.RoleUser, domain.RoleOrganizer, operator); err != nil {
		t.Fatal(err)
	}
	if err := users.ChangeRole(t.Context(), user.ID, domain.RoleUser, domain.RoleOrganizer, operator); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second change: %v, want ErrNotFound", err)
	}
	// A change that cannot be recorded must not happen. The role is checked below.
	if err := users.ChangeRole(t.Context(), user.ID, domain.RoleOrganizer, domain.RoleUser, ""); err == nil {
		t.Error("changed a role without an operator")
	}
	if got := query[string](t, f, `
		SELECT string_agg(concat_ws(',', from_role, to_role, operator), ';') FROM role_changes WHERE user_id = $1`,
		user.ID); got != "user,organizer,"+operator {
		t.Errorf("records = %q", got)
	}
	next, err := f.auth.Refresh(t.Context(), tokens.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.verifier.Verify(next.Access); err != nil || got.Role != "organizer" {
		t.Errorf("role after refresh = %q, %v", got.Role, err)
	}
}
