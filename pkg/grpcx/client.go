package grpcx

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
)

// defaultTimeout applies to RPCs without a policy.
const defaultTimeout = 2 * time.Second

// CallPolicy limits one RPC, see docs/pre-coding/05-api-contract.md, section
// 2.2.
type CallPolicy struct {
	Timeout time.Duration
	// Retry allows two more attempts when the service is unavailable. Only set
	// it for reads: repeating a Refresh, for example, looks like token theft.
	Retry bool
}

// ClientOptions configures a connection to one service.
type ClientOptions struct {
	Addr string
	// Service is the expected name in the certificate, for example
	// "auth-service".
	Service string
	TLS     TLSConfig
	// Policies is keyed by full method name.
	Policies map[string]CallPolicy
}

// Dial returns a connection that is established in the background, so it
// succeeds even while the service is down. Its calls return *apperror.Error.
// The caller must close it.
func Dial(opts ClientOptions) (*grpc.ClientConn, error) {
	creds, err := opts.TLS.clientCredentials(opts.Service)
	if err != nil {
		return nil, err
	}
	serviceConfig, err := serviceConfigJSON(opts.Policies)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(opts.Addr,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultServiceConfig(serviceConfig),
		// Otherwise a DNS record could change timeouts and retries.
		grpc.WithDisableServiceConfig(),
		grpc.WithUnaryInterceptor(clientInterceptor),
		grpc.WithConnectParams(grpc.ConnectParams{
			// The default of two minutes delays recovery after a restart.
			Backoff:           backoff.Config{BaseDelay: 200 * time.Millisecond, Multiplier: 1.6, Jitter: 0.2, MaxDelay: 5 * time.Second},
			MinConnectTimeout: 5 * time.Second,
		}),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second}),
	)
	if err != nil {
		return nil, fmt.Errorf("client for %s: %w", opts.Service, err)
	}
	return conn, nil
}

type methodName struct {
	Service string `json:"service,omitempty"`
	Method  string `json:"method,omitempty"`
}

type retryPolicy struct {
	MaxAttempts          int      `json:"maxAttempts"`
	InitialBackoff       string   `json:"initialBackoff"`
	MaxBackoff           string   `json:"maxBackoff"`
	BackoffMultiplier    float64  `json:"backoffMultiplier"`
	RetryableStatusCodes []string `json:"retryableStatusCodes"`
}

type methodConfig struct {
	Name        []methodName `json:"name"`
	Timeout     string       `json:"timeout"`
	RetryPolicy *retryPolicy `json:"retryPolicy,omitempty"`
}

func serviceConfigJSON(policies map[string]CallPolicy) (string, error) {
	health := strings.Split(healthpb.Health_Check_FullMethodName, "/")
	methods := []methodConfig{
		{Name: []methodName{{}}, Timeout: seconds(defaultTimeout)},
		// Slightly longer than the check itself may take in the service.
		{Name: []methodName{{health[1], health[2]}}, Timeout: seconds(healthCheckTimeout + 500*time.Millisecond)},
	}
	for full, policy := range policies {
		parts := strings.Split(full, "/")
		if len(parts) != 3 || policy.Timeout <= 0 {
			return "", fmt.Errorf("invalid call policy for %q", full)
		}
		config := methodConfig{Name: []methodName{{parts[1], parts[2]}}, Timeout: seconds(policy.Timeout)}
		if policy.Retry {
			config.RetryPolicy = &retryPolicy{
				MaxAttempts:          3,
				InitialBackoff:       "0.05s",
				MaxBackoff:           "0.5s",
				BackoffMultiplier:    2,
				RetryableStatusCodes: []string{"UNAVAILABLE"},
			}
		}
		methods = append(methods, config)
	}
	raw, err := json.Marshal(map[string]any{
		"loadBalancingConfig": []map[string]any{{"round_robin": map[string]any{}}},
		"methodConfig":        methods,
	})
	return string(raw), err
}

func seconds(d time.Duration) string { return fmt.Sprintf("%.3fs", d.Seconds()) }
