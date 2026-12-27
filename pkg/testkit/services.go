package testkit

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/migrator"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/pkg/redisx"
)

// Keep in step with docker-compose.yml.
const redisImage = "redis:8.12.2-alpine"

// Migrate applies all migrations of a service.
func (p *Postgres) Migrate(t testing.TB, service string) {
	t.Helper()
	m, err := migrator.Open(p.Config(service, Migrator), MigrationsDir(service))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Up(); err != nil {
		t.Errorf("migrate %s: %v", service, err)
	}
	if err := m.Close(); err != nil {
		t.Errorf("close migrator: %v", err)
	}
}

// Open returns a pool with the app role of a service.
func (p *Postgres) Open(t testing.TB, service string) *pgxpool.Pool {
	t.Helper()
	db, err := postgres.Open(context.Background(), p.Config(service, App))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// Redis is a running server.
type Redis struct {
	Config    redisx.Config
	container testcontainers.Container
}

// StartRedis runs Redis until the test ends.
func StartRedis(t testing.TB) *Redis {
	t.Helper()
	ctx := t.Context()
	container, err := testcontainers.Run(ctx, redisImage,
		testcontainers.WithCmd("redis-server", "--requirepass", testPassword, "--save", ""),
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithWaitStrategyAndDeadline(time.Minute, wait.ForListeningPort("6379/tcp")),
	)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start redis: %v", err)
	}
	addr, err := container.PortEndpoint(ctx, "6379/tcp", "")
	if err != nil {
		t.Fatalf("redis address: %v", err)
	}
	return &Redis{
		container: container,
		Config:    redisx.Config{Addr: addr, Password: config.Secret(testPassword), PoolSize: 10},
	}
}

// Stop simulates an outage.
func (r *Redis) Stop(t testing.TB) {
	t.Helper()
	timeout := time.Second
	if err := r.container.Stop(t.Context(), &timeout); err != nil {
		t.Fatalf("stop redis: %v", err)
	}
}

// NewJWTKey returns a new key pair as base64-encoded PEM.
func NewJWTKey(t testing.TB) (private, public string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(kind string, der []byte) string {
		return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	return encode("PRIVATE KEY", privateDER), encode("PUBLIC KEY", publicDER)
}

// FreeAddr returns a local address that was free a moment ago.
func FreeAddr(t testing.TB) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lis.Close() }()
	return lis.Addr().String()
}
