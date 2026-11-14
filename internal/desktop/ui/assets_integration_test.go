package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"personal-relay/internal/desktop/bridge"
	workerruntime "personal-relay/internal/desktop/runtime"
)

// Run with RELAY_TEST_PACKAGED=1 while release assets are generated. This exercises
// the exact private context copied into the distributed binary, not source modes.
func TestPackagedWorkerRuntimeIntegration(t *testing.T) {
	if os.Getenv("RELAY_TEST_PACKAGED") != "1" {
		t.Skip("set RELAY_TEST_PACKAGED=1 with generated release assets")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	dir, err := WorkerContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	for _, name := range []string{"relay-worker", "deploy/worker/start.sh", "deploy/worker/launch.sh", "deploy/worker/xdg-open"} {
		info, e := os.Stat(filepath.Join(dir, name))
		if e != nil {
			t.Fatal(e)
		}
		if info.Mode().Perm() != 0700 {
			t.Fatalf("context file %s is not private: %o", name, info.Mode().Perm())
		}
	}
	suffix, err := randomHex(5)
	if err != nil {
		t.Fatal(err)
	}
	id := "test-asset-" + suffix
	image := "personal-relay-worker-test-" + suffix
	container := "relay-desktop-" + id
	defer func() {
		_ = exec.Command("docker", "rm", "-f", container).Run()
		_ = exec.Command("docker", "volume", "rm", container+"-home").Run()
		_ = exec.Command("docker", "image", "rm", image).Run()
	}()
	project := t.TempDir()
	m, err := workerruntime.New(workerruntime.Config{ID: id, Project: project, Image: image})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Build(ctx, dir); err != nil {
		t.Fatalf("build: %v", err)
	}
	if err = m.Create(ctx); err != nil {
		details, _ := exec.Command("docker", "inspect", "--format", "{{.State.Error}}", container).Output()
		t.Fatalf("create: %v (%s)", err, details)
	}
	rw, err := m.Attach(ctx)
	if err != nil {
		t.Fatal(err)
	}
	session, err := bridge.New(rw, true, nil)
	if err != nil {
		rw.Close()
		t.Fatal(err)
	}
	defer session.Close()
	for {
		conn, e := session.Open(ctx, bridge.Request{Kind: "local", Target: "browser"})
		if e == nil {
			conn.Close()
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(fmt.Errorf("worker browser unavailable: %w", e))
		case <-time.After(250 * time.Millisecond):
		}
	}
}
