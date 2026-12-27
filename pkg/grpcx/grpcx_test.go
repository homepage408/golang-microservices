package grpcx

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	authv1 "github.com/homepage408/golang-microservices/gen/auth/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/pkg/requestid"
)

var allowed = AllowedCallers{
	authv1.AuthService_Register_FullMethodName:   {"gateway"},
	authv1.AuthService_Login_FullMethodName:      {"gateway"},
	authv1.AuthService_Refresh_FullMethodName:    {"gateway"},
	authv1.AuthService_Logout_FullMethodName:     {"gateway"},
	authv1.AuthService_GetAccount_FullMethodName: {"user-service"},
}

type fakeAuth struct {
	authv1.UnimplementedAuthServiceServer
	login func(context.Context) error
}

func (f *fakeAuth) Login(ctx context.Context, _ *authv1.LoginRequest) (*authv1.LoginResponse, error) {
	if f.login == nil {
		return &authv1.LoginResponse{}, nil
	}
	return &authv1.LoginResponse{}, f.login(ctx)
}

func (f *fakeAuth) GetAccount(context.Context, *authv1.GetAccountRequest) (*authv1.GetAccountResponse, error) {
	return &authv1.GetAccountResponse{}, nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type running struct {
	addr string
	logs *syncBuffer
	stop func() error
}

func start(t *testing.T, tls TLSConfig, auth authv1.AuthServiceServer, ready func(context.Context) error) running {
	t.Helper()
	logs := &syncBuffer{}
	server, err := NewServer(ServerOptions{
		TLS: tls, Log: logger.New(logs, slog.LevelDebug, "auth-service", "local"),
		Allowed: allowed, Ready: ready, DrainTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	authv1.RegisterAuthServiceServer(server.Registrar(), auth)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, lis) }()
	stop := sync.OnceValue(func() error { cancel(); return <-done })
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("server: %v", err)
		}
	})
	return running{lis.Addr().String(), logs, stop}
}

func dial(t *testing.T, addr string, tls TLSConfig, policies map[string]CallPolicy) *grpc.ClientConn {
	t.Helper()
	conn, err := Dial(ClientOptions{Addr: addr, Service: "auth-service", TLS: tls, Policies: policies})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func healthy(context.Context) error { return nil }

func TestCallersAreVerified(t *testing.T) {
	t.Parallel()
	ca, otherCA := newCA(t), newCA(t)
	server := start(t, ca.issue(t, "auth-service"), &fakeAuth{}, healthy)

	login := func(c authv1.AuthServiceClient) error {
		_, err := c.Login(t.Context(), &authv1.LoginRequest{})
		return err
	}
	getAccount := func(c authv1.AuthServiceClient) error {
		_, err := c.GetAccount(t.Context(), &authv1.GetAccountRequest{})
		return err
	}
	foreign := otherCA.issue(t, "gateway")
	foreign.CAFile = ca.issue(t, "gateway").CAFile

	for _, tt := range []struct {
		name string
		tls  TLSConfig
		call func(authv1.AuthServiceClient) error
		want codes.Code
	}{
		{"gateway may log in", ca.issue(t, "gateway"), login, codes.OK},
		{"user-service may get accounts", ca.issue(t, "user-service"), getAccount, codes.OK},
		{"user-service may not log in", ca.issue(t, "user-service"), login, codes.PermissionDenied},
		{"gateway may not get accounts", ca.issue(t, "gateway"), getAccount, codes.PermissionDenied},
		{"certificate from another CA", foreign, login, codes.Unavailable},
		{"no TLS", TLSConfig{}, login, codes.Unavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(authv1.NewAuthServiceClient(dial(t, server.addr, tt.tls, nil)))
			if got := statusCode(err); got != tt.want {
				t.Errorf("code = %s, want %s (%v)", got, tt.want, err)
			}
		})
	}

	t.Run("a service cannot pose as another", func(t *testing.T) {
		t.Parallel()
		impostor := start(t, ca.issue(t, "user-service"), &fakeAuth{}, healthy)
		err := login(authv1.NewAuthServiceClient(dial(t, impostor.addr, ca.issue(t, "gateway"), nil)))
		if got := statusCode(err); got != codes.Unavailable {
			t.Errorf("code = %s, want Unavailable", got)
		}
	})
}

func statusCode(err error) codes.Code {
	if err == nil {
		return codes.OK
	}
	return status.Code(errors.Unwrap(err))
}

func TestRequestContextIsForwarded(t *testing.T) {
	t.Parallel()
	var gotID string
	var got Identity
	server := start(t, TLSConfig{}, &fakeAuth{login: func(ctx context.Context) error {
		gotID, got = requestid.FromContext(ctx), IdentityFrom(ctx)
		return nil
	}}, healthy)
	client := authv1.NewAuthServiceClient(dial(t, server.addr, TLSConfig{}, nil))

	want := Identity{UserID: "u-1", Role: "user", ClientIP: "192.0.2.1"}
	ctx := WithIdentity(requestid.NewContext(t.Context(), "req-1"), want)
	// Metadata set elsewhere must be dropped.
	ctx = metadata.AppendToOutgoingContext(ctx, userIDKey, "attacker", "x-other", "1")
	if _, err := client.Login(ctx, &authv1.LoginRequest{}); err != nil {
		t.Fatal(err)
	}
	if gotID != "req-1" || got != want {
		t.Errorf("service saw %q %+v", gotID, got)
	}
	if !strings.Contains(server.logs.String(), `"request_id":"req-1"`) {
		t.Errorf("request ID is missing in the log: %s", server.logs)
	}

	// Without an identity, the service must not see one either.
	ctx = metadata.AppendToOutgoingContext(t.Context(), userIDKey, "attacker", userRoleKey, "admin")
	if _, err := client.Login(ctx, &authv1.LoginRequest{}); err != nil {
		t.Fatal(err)
	}
	if gotID == "" || got != (Identity{}) {
		t.Errorf("service saw %q %+v", gotID, got)
	}
}

func TestErrorsAndPanics(t *testing.T) {
	t.Parallel()
	const secret = "relation users does not exist"
	var next func(context.Context) error
	server := start(t, TLSConfig{}, &fakeAuth{login: func(ctx context.Context) error { return next(ctx) }}, healthy)
	client := authv1.NewAuthServiceClient(dial(t, server.addr, TLSConfig{}, nil))

	for _, tt := range []struct {
		name string
		run  func(context.Context) error
		want apperror.Code
	}{
		{"internal", func(context.Context) error { return errors.New(secret) }, apperror.Internal},
		{"panic", func(context.Context) error { panic(secret) }, apperror.Internal},
		{"known", func(context.Context) error { return apperror.Wrap(apperror.InvalidCredentials, errors.New(secret)) }, apperror.InvalidCredentials},
		{"after a panic", func(context.Context) error { return nil }, ""},
	} {
		next = tt.run
		_, err := client.Login(t.Context(), &authv1.LoginRequest{Password: "do-not-log-me"})
		if tt.want == "" {
			if err != nil {
				t.Errorf("%s: %v", tt.name, err)
			}
			continue
		}
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Code != tt.want {
			t.Errorf("%s: error = %v, want %s", tt.name, err, tt.want)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: cause reached the caller: %v", tt.name, err)
		}
	}
	logs := server.logs.String()
	if strings.Count(logs, secret) < 3 {
		t.Errorf("causes are missing in the log: %s", logs)
	}
	if strings.Contains(logs, "do-not-log-me") {
		t.Error("the request body was logged")
	}
}

func TestTimeoutPolicy(t *testing.T) {
	t.Parallel()
	server := start(t, TLSConfig{}, &fakeAuth{login: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}}, healthy)
	client := authv1.NewAuthServiceClient(dial(t, server.addr, TLSConfig{}, map[string]CallPolicy{
		authv1.AuthService_Login_FullMethodName: {Timeout: 100 * time.Millisecond},
	}))
	_, err := client.Login(t.Context(), &authv1.LoginRequest{})
	if got := apperror.From(err).Code; got != apperror.UpstreamTimeout {
		t.Errorf("code = %s, want %s", got, apperror.UpstreamTimeout)
	}
}

func TestShutdownFinishesRunningCalls(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	server := start(t, TLSConfig{}, &fakeAuth{login: func(context.Context) error {
		close(entered)
		<-release
		return nil
	}}, healthy)
	client := authv1.NewAuthServiceClient(dial(t, server.addr, TLSConfig{}, nil))

	result := make(chan error, 1)
	go func() {
		_, err := client.Login(context.Background(), &authv1.LoginRequest{})
		result <- err
	}()
	<-entered
	stopped := make(chan error, 1)
	go func() { stopped <- server.stop() }()
	close(release)

	if err := <-result; err != nil {
		t.Errorf("running call failed: %v", err)
	}
	if err := <-stopped; err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()
	var checks atomic.Int32
	up := start(t, TLSConfig{}, &fakeAuth{}, func(context.Context) error { checks.Add(1); return nil })
	down := start(t, TLSConfig{}, &fakeAuth{}, func(context.Context) error { return errors.New("no database") })

	conn := dial(t, up.addr, TLSConfig{}, nil)
	for range 20 {
		if !Healthy(t.Context(), conn) {
			t.Fatal("service is not healthy")
		}
	}
	if n := checks.Load(); n > 5 {
		t.Errorf("20 health checks caused %d database checks", n)
	}
	if Healthy(t.Context(), dial(t, down.addr, TLSConfig{}, nil)) {
		t.Error("service without a database is healthy")
	}
	if err := up.stop(); err != nil {
		t.Fatal(err)
	}
	if Healthy(t.Context(), conn) {
		t.Error("stopped service is healthy")
	}
}

func TestEveryRPCNeedsAllowedCallers(t *testing.T) {
	t.Parallel()
	server, err := NewServer(ServerOptions{Log: slog.New(slog.DiscardHandler), Ready: healthy, Allowed: AllowedCallers{
		authv1.AuthService_Login_FullMethodName: {"gateway"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	authv1.RegisterAuthServiceServer(server.Registrar(), &fakeAuth{})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	err = server.Serve(t.Context(), lis)
	if err == nil || !strings.Contains(err.Error(), "Refresh") || strings.Contains(err.Error(), "Login") {
		t.Errorf("Serve() = %v, want the RPCs without a rule", err)
	}
}

func TestRunWithoutTLSNeedsLoopback(t *testing.T) {
	t.Parallel()
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	for addr, allowed := range map[string]bool{
		"127.0.0.1:0": true, "localhost:0": true, "[::ffff:127.0.0.1]:0": true,
		":0": false, "0.0.0.0:0": false, "[::]:0": false, "192.0.2.1:0": false, "example.com:0": false, "": false,
	} {
		server, err := NewServer(ServerOptions{Addr: addr, Log: slog.New(slog.DiscardHandler), Ready: healthy})
		if err != nil {
			t.Fatal(err)
		}
		// The context has ended, so an accepted address stops at once.
		err = server.Run(stopped)
		if refused := err != nil && strings.Contains(err.Error(), "without TLS"); refused == allowed {
			t.Errorf("Run() on %q = %v, want allowed = %v", addr, err, allowed)
		}
	}
}

func TestTLSConfigValidate(t *testing.T) {
	t.Parallel()
	full := TLSConfig{CertFile: "a", KeyFile: "b", CAFile: "c"}
	for _, tt := range []struct {
		name   string
		config TLSConfig
		env    config.Environment
		valid  bool
	}{
		{"off locally", TLSConfig{}, config.Local, true},
		{"on locally", full, config.Local, true},
		{"on in production", full, config.Production, true},
		{"off in production", TLSConfig{}, config.Production, false},
		{"off in staging", TLSConfig{}, config.Staging, false},
		{"incomplete", TLSConfig{CertFile: "a"}, config.Local, false},
	} {
		if err := tt.config.Validate(tt.env); (err == nil) != tt.valid {
			t.Errorf("%s: Validate() = %v, want valid = %v", tt.name, err, tt.valid)
		}
	}
}

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newCA(t *testing.T) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCA{cert, key}
}

func (ca testCA) issue(t *testing.T, service string) TLSConfig {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: service}, DNSNames: []string{service},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, kind string, content []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: content}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	return TLSConfig{
		CertFile: write("cert.pem", "CERTIFICATE", der),
		KeyFile:  write("key.pem", "PRIVATE KEY", keyDER),
		CAFile:   write("ca.pem", "CERTIFICATE", ca.cert.Raw),
	}
}
