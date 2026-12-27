//go:build load

// Package load measures how fast booking-service sells one popular ticket type.
// Run it with "make load".
package load

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	bookingv1 "github.com/homepage408/golang-microservices/gen/booking/v1"
	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/grpcx"
	"github.com/homepage408/golang-microservices/pkg/testkit"
)

const (
	buyers = 10_000
	stock  = 5_000
	// inFlight is the number of requests at the same time.
	inFlight = 200
)

func newID() string { return uuid.Must(uuid.NewV7()).String() }

func TestOneTicketType(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "booking-service")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./services/booking-service/cmd")
	build.Dir = testkit.RepoRoot()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, conns := range []int{10, 25} {
		t.Run("pool "+strconv.Itoa(conns), func(t *testing.T) { measure(t, bin, conns) })
	}
}

func measure(t *testing.T, bin string, conns int) {
	pg := testkit.StartPostgres(t)
	pg.Migrate(t, "booking")
	db, cfg, addr := pg.Open(t, "booking"), pg.Config("booking", testkit.App), testkit.FreeAddr(t)

	cmd := exec.Command(bin)
	cmd.Env = []string{
		"ENV=local", "LOG_LEVEL=error", "GRPC_ADDR=" + addr, "KAFKA_BROKERS=127.0.0.1:1", "KAFKA_TLS=false",
		"DB_HOST=" + cfg.Host, "DB_PORT=" + strconv.Itoa(int(cfg.Port)), "DB_NAME=" + cfg.Name, "DB_USER=" + cfg.User,
		"DB_PASSWORD=" + cfg.Password.Reveal(), "DB_SSLMODE=disable", "DB_MAX_CONNS=" + strconv.Itoa(conns), "DB_MIN_CONNS=" + strconv.Itoa(conns),
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() })

	event, ticketType := newID(), newID()
	if _, err := db.Exec(t.Context(), `
		INSERT INTO ticket_inventory (ticket_type_id, event_id, event_title, name, price_amount, currency, total, sales_start_at, sales_end_at)
		VALUES ($1, $2, 'Konser', 'Reguler', 250000, 'IDR', $3, now() - interval '1 hour', now() + interval '1 hour')`, ticketType, event, stock); err != nil {
		t.Fatal(err)
	}
	conn, err := grpcx.Dial(grpcx.ClientOptions{Addr: addr, Service: "booking-service", Policies: map[string]grpcx.CallPolicy{
		bookingv1.BookingService_CreateBooking_FullMethodName: {Timeout: 5 * time.Second},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, err := healthpb.NewHealthClient(conn).Check(t.Context(), &healthpb.HealthCheckRequest{}); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	client := bookingv1.NewBookingServiceClient(conn)

	// How many connections work or wait for the lock of the stock.
	var samples, active, waiting int
	sampling, stop := context.WithCancel(t.Context())
	var sampler sync.WaitGroup
	sampler.Go(func() {
		for sampling.Err() == nil {
			var a, w int
			if db.QueryRow(sampling, `
				SELECT count(*) FILTER (WHERE state <> 'idle'), count(*) FILTER (WHERE wait_event_type = 'Lock')
				  FROM pg_stat_activity WHERE usename = current_user AND pid <> pg_backend_pid()`).Scan(&a, &w) == nil {
				samples, active, waiting = samples+1, active+a, waiting+w
			}
			time.Sleep(20 * time.Millisecond)
		}
	})

	var mu sync.Mutex
	var booked, refused []time.Duration
	var soldOut time.Duration
	other := map[apperror.Code]int{}
	var nextBuyer atomic.Int64
	started := time.Now()
	var wg sync.WaitGroup
	for range inFlight {
		wg.Go(func() {
			for nextBuyer.Add(1) <= buyers {
				ctx := grpcx.WithIdentity(t.Context(), grpcx.Identity{UserID: newID(), Role: "user"})
				begin := time.Now()
				_, err := client.CreateBooking(ctx, &bookingv1.CreateBookingRequest{
					EventId: event, IdempotencyKey: newID(), Items: []*bookingv1.CreateBookingRequest_Item{{TicketTypeId: ticketType, Quantity: 1}},
				})
				took := time.Since(begin)
				mu.Lock()
				switch code := apperror.From(err).Code; {
				case err == nil:
					booked, soldOut = append(booked, took), time.Since(started)
				case code == apperror.TicketsUnavailable:
					refused = append(refused, took)
				default:
					other[code]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	total := time.Since(started)
	stop()
	sampler.Wait()

	if len(booked) != stock || len(refused) != buyers-stock || len(other) > 0 {
		t.Errorf("%d booked, %d refused, others %v", len(booked), len(refused), other)
	}
	var reserved int
	if err := db.QueryRow(t.Context(), `SELECT reserved FROM ticket_inventory`).Scan(&reserved); err != nil || reserved != stock {
		t.Errorf("reserved = %d, %v", reserved, err)
	}
	p := func(d []time.Duration, percent int) time.Duration {
		if len(d) == 0 {
			return 0
		}
		slices.Sort(d)
		return d[(len(d)-1)*percent/100].Round(time.Millisecond)
	}
	t.Logf("%.0f bookings/s, sold out after %s; booked p50 %s p95 %s p99 %s", float64(len(booked))/soldOut.Seconds(), soldOut.Round(time.Millisecond), p(booked, 50), p(booked, 95), p(booked, 99))
	t.Logf("refused p50 %s p95 %s, all %d requests in %s", p(refused, 50), p(refused, 95), buyers, total.Round(time.Millisecond))
	t.Logf("on average %.1f of %d connections busy, %.1f waiting for a lock", float64(active)/float64(max(samples, 1)), conns, float64(waiting)/float64(max(samples, 1)))
}
