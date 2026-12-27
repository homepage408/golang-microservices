//go:build integration

package e2e

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/homepage408/golang-microservices/pkg/testkit"
)

// TestEvents registers users and never asks for a profile, so profiles can only
// come from events.
func TestEvents(t *testing.T) {
	t.Parallel()
	kafka := testkit.NewKafka(t)
	p := start(t, kafka.Config.Brokers[0])
	users, auth := p.pg.Open(t, "user"), p.pg.Open(t, "auth")

	register := func(t *testing.T, email string) {
		t.Helper()
		p.browser(t, "198.51.100.9").expect(t, "POST", "/auth/register",
			`{"email":"`+email+`","password":"`+pass+`","full_name":"Budi"}`, 201, "")
	}
	profiles := func(t *testing.T, email string) (n int) {
		t.Helper()
		if err := users.QueryRow(t.Context(), `SELECT count(*) FROM user_profiles WHERE email = $1`, email).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitForProfile := func(t *testing.T, email string) {
		t.Helper()
		// Longer than a lease, after which failed events are sent again.
		for deadline := time.Now().Add(80 * time.Second); profiles(t, email) != 1; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no profile for %s\n%s", email, p.logs)
			}
		}
	}
	tool := func(t *testing.T, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", append([]string{"run"}, args...)...) //nolint:gosec // fixed arguments
		cmd.Dir = testkit.RepoRoot()
		cmd.Env = append(os.Environ(), "ENV=local", "KAFKA_TLS=false", "KAFKA_TOPIC_REPLICATION=1", "KAFKA_BROKERS="+kafka.Config.Brokers[0])
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	register(t, "awal@example.com")
	var attempts int
	for deadline := time.Now().Add(20 * time.Second); attempts == 0; time.Sleep(100 * time.Millisecond) {
		if err := auth.QueryRow(t.Context(), `SELECT max(attempts) FROM outbox_events WHERE last_error IS NOT NULL`).Scan(&attempts); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no failed attempt was recorded\n%s", p.logs)
		}
	}
	if n := profiles(t, "awal@example.com"); n != 0 {
		t.Fatalf("%d profiles without Kafka", n)
	}

	kafka.Start(t)
	if out := tool(t, "./tools/topics"); !strings.Contains(out, "23 topics ready, 23 created") {
		t.Errorf("topics: %s", out)
	}
	waitForProfile(t, "awal@example.com")
	started := time.Now()
	register(t, "kedua@example.com")
	waitForProfile(t, "kedua@example.com")
	t.Logf("a profile takes %s when everything runs", time.Since(started).Round(time.Millisecond))

	const group = "user-service.user.registered"
	if out := tool(t, "./tools/dlq", "list"); strings.Count(out, "\n") != 9 || !strings.Contains(out, group) {
		t.Errorf("dlq list: %s", out)
	}
	if out := tool(t, "./tools/dlq", "replay", group); !strings.HasPrefix(out, "0 messages") {
		t.Errorf("dlq replay: %s", out)
	}
	if strings.Contains(p.logs.String(), "@example.com") {
		t.Error("the logs contain email addresses")
	}
}
