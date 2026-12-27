// Package testkit starts real dependencies in containers for integration tests.
package testkit

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/postgres"
)

// Keep in step with docker-compose.yml.
const postgresImage = "postgres:18.7-alpine"

const testPassword = "integration-test-only"

// Role selects one of the two database roles of a service.
type Role string

// Roles created by deploy/postgres/init.sh.
const (
	App      Role = "app"
	Migrator Role = "migrator"
)

var services = []string{"auth", "user", "event", "booking", "payment", "notification"}

// Postgres is a server with the databases and roles of all services.
type Postgres struct {
	port      uint16
	container testcontainers.Container
}

// StartPostgres runs PostgreSQL with the same init script as local
// development. The container is removed when the test ends.
func StartPostgres(t testing.TB) *Postgres {
	t.Helper()
	ctx := t.Context()

	env := map[string]string{"POSTGRES_PASSWORD": testPassword}
	for _, service := range services {
		prefix := strings.ToUpper(service)
		env[prefix+"_DB_PASSWORD"] = testPassword
		env[prefix+"_DB_MIGRATOR_PASSWORD"] = testPassword
	}

	port := reservePort(t)
	container, err := testcontainers.Run(ctx, postgresImage,
		testcontainers.WithEnv(env),
		withFixedPort("5432/tcp", port),
		testcontainers.WithFiles(testcontainers.ContainerFile{
			HostFilePath:      filepath.Join(RepoRoot(), "deploy", "postgres", "init.sh"),
			ContainerFilePath: "/docker-entrypoint-initdb.d/10-init.sh",
			FileMode:          0o755,
		}),
		testcontainers.WithWaitStrategyAndDeadline(time.Minute, wait.ForAll(
			// The first occurrence is the temporary server used during init.
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
			wait.ForListeningPort("5432/tcp"),
		)),
	)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}

	return &Postgres{port: port, container: container}
}

// Stop simulates an outage. Start ends it, with the same data and address.
func (p *Postgres) Stop(t testing.TB) {
	t.Helper()
	timeout := 5 * time.Second
	if err := p.container.Stop(t.Context(), &timeout); err != nil {
		t.Fatalf("stop postgres: %v", err)
	}
}

// Start runs the server again after Stop.
func (p *Postgres) Start(t testing.TB) {
	t.Helper()
	if err := p.container.Start(t.Context()); err != nil {
		t.Fatalf("start postgres again: %v", err)
	}
}

// Config returns the settings to connect to the database of a service.
func (p *Postgres) Config(service string, role Role) postgres.Config {
	return postgres.Config{
		Host: loopback, Port: p.port,
		Name: service + "_db", User: service + "_" + string(role),
		Password: config.Secret(testPassword), SSLMode: "disable",
		MaxConns: 10, MinConns: 0,
		MaxConnLifetime: time.Hour, MaxConnIdleTime: time.Hour, HealthCheckPeriod: time.Minute,
	}
}

// RepoRoot returns the absolute path of the repository.
func RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// MigrationsDir returns the migrations directory of a service.
func MigrationsDir(service string) string {
	return filepath.Join(RepoRoot(), "services", service+"-service", "migrations")
}
