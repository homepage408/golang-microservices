//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/homepage408/golang-microservices/pkg/migrator"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/pkg/testkit"
)

const (
	insufficientPrivilege = "42501"
	uniqueViolation       = "23505"
)

func TestDatabases(t *testing.T) {
	t.Parallel()
	pg := testkit.StartPostgres(t)

	for service, latest := range map[string]uint{"auth": 2, "user": 1} {
		t.Run(service+" migrations", func(t *testing.T) {
			m, err := migrator.Open(pg.Config(service, testkit.Migrator), testkit.MigrationsDir(service))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := m.Close(); err != nil {
					t.Errorf("close migrator: %v", err)
				}
			})

			requireVersion(t, m, 0)
			for _, step := range []struct {
				name    string
				run     func() error
				version uint
			}{
				{"up", m.Up, latest},
				{"down", m.Down, latest - 1},
				{"up again", m.Up, latest},
				{"up without pending migrations", m.Up, latest},
			} {
				if err := step.run(); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				requireVersion(t, m, step.version)
			}
		})
	}

	t.Run("app role can only change data", func(t *testing.T) {
		db := open(t, pg.Config("auth", testkit.App))
		const insert = `INSERT INTO users (email, password_hash, full_name) VALUES ($1, 'hash', 'Budi')`

		if _, err := db.Exec(t.Context(), insert, "Budi@example.com"); err != nil {
			t.Fatalf("insert: %v", err)
		}
		_, err := db.Exec(t.Context(), insert, "budi@EXAMPLE.com")
		requireCode(t, err, uniqueViolation)

		for _, sql := range []string{
			`CREATE TABLE evil (id int)`,
			`ALTER TABLE users ADD COLUMN evil int`,
			`DROP TABLE users`,
			`TRUNCATE users CASCADE`,
			`UPDATE role_changes SET operator = 'x'`,
			`DELETE FROM role_changes`,
			`UPDATE migrations.schema_migrations SET version = 0`,
		} {
			_, err := db.Exec(t.Context(), sql)
			t.Logf("%s: %v", sql, err)
			requireCode(t, err, insufficientPrivilege)
		}
	})

	t.Run("roles cannot reach other databases", func(t *testing.T) {
		for _, role := range []testkit.Role{testkit.App, testkit.Migrator} {
			cfg := pg.Config("auth", role)
			for _, name := range []string{"user_db", "payment_db", "postgres"} {
				cfg.Name = name
				db, err := postgres.Open(t.Context(), cfg)
				if err == nil {
					db.Close()
				}
				requireCode(t, err, insufficientPrivilege)
			}
		}
	})
}

func open(t *testing.T, cfg postgres.Config) *pgxpool.Pool {
	t.Helper()
	db, err := postgres.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func requireVersion(t *testing.T, m *migrator.Migrator, want uint) {
	t.Helper()
	got, dirty, err := m.Version()
	if err != nil || dirty || got != want {
		t.Fatalf("version = %d (dirty %v, error %v), want %d", got, dirty, err, want)
	}
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("error = %v, want SQLSTATE %s", err, code)
	}
}
