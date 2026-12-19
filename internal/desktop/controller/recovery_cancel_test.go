package controller

import (
	"context"
	"testing"
	"testing/synctest"

	"personal-relay/internal/desktop/remote"
	workerruntime "personal-relay/internal/desktop/runtime"
)

type pausedRecovery struct {
	cancelledRemote
	closes int
}

func (r *pausedRecovery) RecoverTokens(ctx context.Context, _ string) (string, string, string, error) {
	<-ctx.Done()
	return "", "", "", ctx.Err()
}
func (r *pausedRecovery) Close() error { r.closes++; return nil }

func TestCancelRecoveryReleasesController(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New(&workerruntime.Manager{}, nil)
		peer := &pausedRecovery{}
		c.client = peer
		c.state = "connected"
		c.deployment = remote.Deployment{ID: "fixture", Mode: "subscription"}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- c.Recover(ctx) }()
		synctest.Wait()
		if err := c.Disconnect(t.Context()); err == nil {
			t.Error("disconnect overlapped recovery")
		}
		if err := c.Recover(t.Context()); err == nil {
			t.Error("second recovery accepted")
		}
		if c.Status().State != "connected" {
			t.Error("lost connection during recovery")
		}
		cancel()
		if err := <-result; err == nil {
			t.Fatal("cancelled recovery succeeded")
		}
		if c.Status().State != "disconnected" {
			t.Fatal("stale connection after cancellation")
		}
		if err := c.Disconnect(t.Context()); err != nil {
			t.Fatal(err)
		}
		if peer.closes != 1 {
			t.Fatalf("SSH closed %d times", peer.closes)
		}
		if err := c.ConfigureSession("invalid"); err == nil {
			t.Fatal("invalid session accepted")
		}
		if err := c.ConfigureSession("d33e23d3-93e0-4421-a4a6-931dfe170681"); err != nil {
			t.Fatal(err)
		}
	})
}

type logReader struct {
	cancelledRemote
	calls int
}

func (r *logReader) ServerLogs(ctx context.Context, id string) ([]string, error) {
	r.calls++
	return []string{id}, ctx.Err()
}
func TestServerLogsFollowConnectionLifecycle(t *testing.T) {
	c := New(nil, nil)
	peer := &logReader{}
	c.client = peer
	c.deployment.ID = "fixture"
	c.state = "connected"
	if _, err := c.ServerLogs(t.Context(), "fixture"); err == nil {
		t.Fatal("logs before readiness")
	}
	c.state = "ready"
	if _, err := c.ServerLogs(t.Context(), "other"); err == nil {
		t.Fatal("logs for another project")
	}
	if logs, err := c.ServerLogs(t.Context(), "fixture"); err != nil || len(logs) != 1 || logs[0] != "fixture" {
		t.Fatalf("logs %v: %v", logs, err)
	}
	if err := c.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ServerLogs(t.Context(), "fixture"); err == nil {
		t.Fatal("logs after disconnect")
	}
	if peer.calls != 1 {
		t.Fatalf("read logs %d times", peer.calls)
	}
}
