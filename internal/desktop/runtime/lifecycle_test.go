//go:build !windows

package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fakeManager(t *testing.T, v inspect) *Manager {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal([]inspect{v})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "inspect.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
cd "$(dirname "$0")"
echo "$*" >> calls
case "$1" in
 inspect) test ! -f missing && cat inspect.json ;;
 volume) test "$2" = create ;;
 run) if [ "$2" != --rm ]; then rm -f missing; fi ;;
 start) exit 0 ;;
 exec) cat ;;
 *) exit 1 ;;
esac
`
	path := filepath.Join(dir, "docker")
	if err = os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	c, _ := workerFixture()
	return &Manager{Config: c, Docker: path}
}

func calls(t *testing.T, m *Manager) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(filepath.Dir(m.Docker), "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestConcurrentCreateWorker(t *testing.T) {
	_, v := workerFixture()
	v.State.Running = true
	m := fakeManager(t, v)
	if err := os.WriteFile(filepath.Join(filepath.Dir(m.Docker), "missing"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := m.Create(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	log := calls(t, m)
	if strings.Count(log, "volume create ") != 1 || strings.Count(log, "run ") != 2 || strings.Count(log, "start ") != 1 {
		t.Fatal(log)
	}
}

func TestWorkerRefusesMismatchedProject(t *testing.T) {
	_, v := workerFixture()
	v.State.Running = true
	v.Mounts[1].Source = "/tmp/other"
	m := fakeManager(t, v)
	if err := m.Create(t.Context()); err == nil {
		t.Fatal("started another project")
	}
	if _, err := m.Attach(t.Context()); err == nil {
		t.Fatal("attached to another project")
	}
	if err := m.Exec(t.Context(), nil, nil, nil, "true"); err == nil {
		t.Fatal("executed in another project")
	}
	if log := calls(t, m); log != strings.Repeat("inspect relay-desktop-abc\n", 3) {
		t.Fatal(log)
	}
}

func TestStoppedWorker(t *testing.T) {
	_, v := workerFixture()
	m := fakeManager(t, v)
	if err := m.Inspect(t.Context()); err == nil || err.Error() != "worker is not running" {
		t.Fatalf("inspect: %v", err)
	}
}

func TestWorkerExecAndLaunch(t *testing.T) {
	_, v := workerFixture()
	v.State.Running = true
	m := fakeManager(t, v)
	var out bytes.Buffer
	if err := m.Exec(t.Context(), strings.NewReader("input"), &out, nil, "cat"); err != nil || out.String() != "input" {
		t.Fatalf("exec: %v, output %q", err, out.String())
	}
	const id = "abcdef01-1234-5678-90ab-0123456789ab"
	if err := m.Launch(t.Context(), id, "resume", "subscription", true, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if log := calls(t, m); !strings.Contains(log, "exec -it relay-desktop-abc /usr/local/bin/launch.sh "+id+" resume subscription\n") {
		t.Fatal(log)
	}
}

func TestConcurrentWorkerClose(t *testing.T) {
	_, v := workerFixture()
	v.State.Running = true
	m := fakeManager(t, v)
	stream, err := m.Attach(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := stream.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := stream.Write([]byte("closed")); err == nil {
		t.Fatal("write after close succeeded")
	}
}
