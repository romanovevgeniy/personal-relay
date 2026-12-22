package remote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"personal-relay/internal/desktop/bridge"
)

func TestRecoveryTransportDrop(t *testing.T) {
	dropped := make(chan struct{})
	c := recoveryPeerWithDrop(t, 0, func(_ ssh.Channel, _ string, drop func() error) {
		close(dropped)
		drop()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if _, _, _, err := c.RecoverTokens(ctx, "fixture"); err == nil || ctx.Err() != nil {
		t.Fatalf("unexpected recovery result: %v", err)
	}
	select {
	case <-dropped:
	default:
		t.Fatal("peer did not drop connection")
	}
	select {
	case <-c.Done():
	case <-ctx.Done():
		t.Fatal("client did not observe disconnect")
	}
}

type soakSample struct{ goroutines, fds, rss int }

func sampleSoak(t *testing.T, start time.Time, phase string, batches int) soakSample {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(b), "VmRSS:")
	if !ok {
		t.Fatal("missing RSS")
	}
	var rss int
	if _, err := fmt.Sscan(after, &rss); err != nil {
		t.Fatal(err)
	}
	s := soakSample{runtime.NumGoroutine(), len(fds), rss}
	fmt.Printf("phase=%s elapsed_s=%.3f batches=%d goroutines=%d fds=%d rss_kib=%d\n", phase, time.Since(start).Seconds(), batches, s.goroutines, s.fds, s.rss)
	return s
}

// Run separately from the bridge package, which uses the same loopback ports.
// Use scripts/test-soak.sh to avoid retaining verbose subtest output.
func TestDesktopSoak(t *testing.T) {
	raw := os.Getenv("RELAY_SOAK_MINUTES")
	if raw == "" {
		t.Skip("set RELAY_SOAK_MINUTES for the Linux soak test")
	}
	minutes, err := strconv.Atoi(raw)
	if err != nil || minutes < 1 || minutes > 60 {
		t.Fatal("expected 1..60 minutes")
	}
	start := time.Now()
	baseline := sampleSoak(t, start, "baseline", 0)
	batches := 0
	for minute := 1; minute <= minutes; minute++ {
		before := batches
		deadline := start.Add(time.Duration(minute) * time.Minute)
		if !t.Run(fmt.Sprintf("minute-%02d", minute), func(t *testing.T) {
			runWorkerCycle(t, deadline, &batches)
		}) {
			return
		}
		if batches == before {
			t.Fatal("no batches completed in cycle")
		}
		time.Sleep(100 * time.Millisecond)
		sampleSoak(t, start, "drained", batches)
	}
	time.Sleep(3 * time.Second)
	final := sampleSoak(t, start, "idle", batches)
	if final.goroutines > baseline.goroutines || final.fds > baseline.fds {
		t.Fatalf("resources above baseline: %+v -> %+v", baseline, final)
	}
}

func runWorkerCycle(t *testing.T, deadline time.Time, batches *int) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	a, b := net.Pipe()
	host, err := bridge.New(a, true, func(ctx context.Context, r bridge.Request) (net.Conn, error) {
		if r.Kind != "api" {
			return nil, errors.New("unexpected bridge request")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", upstream.Listener.Addr().String())
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- bridge.Worker(ctx, b) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("worker stopped: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("worker shutdown timed out")
		}
	}()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	// Wait for listener startup only. Every request under load must succeed immediately.
	readyBy := time.Now().Add(3 * time.Second)
	for {
		resp, err := client.Get("http://127.0.0.1:3129/soak")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != 204 {
				t.Fatalf("warm-up HTTP %d", resp.StatusCode)
			}
			break
		}
		if !errors.Is(err, syscall.ECONNREFUSED) || time.Now().After(readyBy) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for time.Now().Before(deadline) {
		next := time.Now().Add(time.Second)
		if !t.Run("batch", func(t *testing.T) {
			for i := range 12 {
				t.Run("ssh", func(t *testing.T) {
					t.Parallel()
					switch i % 3 {
					case 0:
						TestRecoverySessionReuse(t)
					case 1:
						TestCancelRecoverySession(t)
					case 2:
						TestRecoveryTransportDrop(t)
					}
				})
			}
			t.Run("worker", func(t *testing.T) {
				t.Parallel()
				resp, err := client.Get("http://127.0.0.1:3129/soak")
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != 204 {
					t.Fatalf("worker HTTP %d", resp.StatusCode)
				}
			})
		}) {
			return
		}
		*batches++
		if next.After(deadline) {
			next = deadline
		}
		time.Sleep(time.Until(next))
	}
}
