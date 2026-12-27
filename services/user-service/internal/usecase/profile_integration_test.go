//go:build integration

package usecase_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/redisx"
	"github.com/homepage408/golang-microservices/pkg/testkit"
	"github.com/homepage408/golang-microservices/services/user-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/user-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/user-service/internal/usecase"
)

type fakeAccounts struct {
	calls int
	err   error
	data  domain.Profile
}

func (f *fakeAccounts) ByID(context.Context, string) (domain.Profile, error) {
	f.calls++
	return f.data, f.err
}

func TestProfile(t *testing.T) {
	t.Parallel()
	pg := testkit.StartPostgres(t)
	pg.Migrate(t, "user")
	db := pg.Open(t, "user")
	server := testkit.StartRedis(t)
	client := redisx.New(server.Config)
	t.Cleanup(func() { _ = client.Close() })

	ctx, log := t.Context(), slog.New(slog.DiscardHandler)
	repo := repository.NewProfiles(db)
	want := domain.Profile{
		UserID: "01941f29-7c00-7000-8000-000000000001", Email: "budi@example.com", FullName: "Budi",
		CreatedAt: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
	}
	accounts := &fakeAccounts{data: want}
	profiles := usecase.New(repo, repository.NewCache(client, 5*time.Minute, log), accounts, log)
	get := func(step string) {
		t.Helper()
		got, err := profiles.Get(ctx, want.UserID)
		if err != nil || !got.CreatedAt.Equal(want.CreatedAt) || got.UserID != want.UserID || got.Email != want.Email || got.FullName != want.FullName {
			t.Fatalf("%s: got %+v, %v", step, got, err)
		}
	}

	get("first request, from auth-service")
	key := "user:profile:v1:" + want.UserID
	if ttl := client.TTL(ctx, key).Val(); ttl < 4*time.Minute || ttl > 6*time.Minute {
		t.Errorf("cache entry expires in %s", ttl)
	}
	get("from the cache")
	if err := client.Del(ctx, key).Err(); err != nil {
		t.Fatal(err)
	}
	get("from the database")
	if accounts.calls != 1 {
		t.Errorf("auth-service was asked %d times, want once", accounts.calls)
	}
	if err := repo.Add(ctx, domain.Profile{UserID: want.UserID, Email: "lain@example.com", FullName: "Lain", CreatedAt: time.Now()}); err != nil {
		t.Errorf("adding a profile twice: %v", err)
	}
	if err := client.Set(ctx, key, "not json", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	get("with a broken cache entry")

	server.Stop(t)
	get("without Redis")

	const unknown = "01941f29-7c00-7000-8000-000000000002"
	accounts.err = domain.ErrNotFound
	if _, err := profiles.Get(ctx, unknown); apperror.From(err).Code != apperror.NotFound {
		t.Errorf("unknown user: %v", err)
	}
	accounts.err = apperror.Wrap(apperror.ServiceUnavailable, errors.New("down"))
	if _, err := profiles.Get(ctx, unknown); apperror.From(err).Code != apperror.ServiceUnavailable {
		t.Errorf("auth-service down: %v", err)
	}
}
