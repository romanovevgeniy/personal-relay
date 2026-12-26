package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEngineChoice(t *testing.T) {
	docker := filepath.Join(t.TempDir(), "docker")
	for _, tc := range []struct{ version, choice, want string }{
		{"Docker version 28", "auto", docker}, {"podman version 6", "", "podman"}, {"Docker version 28", "podman", "podman"}, {"Docker version 28", "invalid", ""},
	} {
		if err := os.WriteFile(docker, []byte("#!/bin/sh\necho "+tc.version+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		got, err := resolveEngine(docker, "podman", tc.choice)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatal(got, err)
		}
	}
}

func TestPodmanIsolation(t *testing.T) {
	c, x := workerFixture()
	x.HostConfig.PidMode = "private"
	x.HostConfig.IpcMode = "private"
	x.HostConfig.UsernsMode = "private"
	x.EffectiveCaps = json.RawMessage("null")
	x.BoundingCaps = json.RawMessage("[]")
	check := func(v inspect, want bool) {
		b, err := json.Marshal([]inspect{v})
		if err != nil {
			t.Fatal(err)
		}
		if err = validateEngineInspect(b, c, true); (err == nil) != want {
			t.Fatalf("want valid=%v, got %v", want, err)
		}
	}
	check(x, true)
	bad := x
	bad.BoundingCaps = json.RawMessage(`["CAP_CHOWN"]`)
	check(bad, false)
	bad = x
	bad.HostConfig.NetworkMode = "host"
	check(bad, false)
	bad = x
	bad.Config.Env = append(bad.Config.Env, "LD_PRELOAD=bad")
	check(bad, false)
}

func TestPodmanEntrypoint(t *testing.T) {
	for _, raw := range []string{`"/usr/local/bin/start.sh"`, `["/usr/local/bin/start.sh"]`} {
		var entry workerEntrypoint
		if err := json.Unmarshal([]byte(raw), &entry); err != nil || len(entry) != 1 || entry[0] != "/usr/local/bin/start.sh" {
			t.Fatal(raw, entry, err)
		}
	}
}

func TestLocalPodmanWorker(t *testing.T) {
	if os.Getenv("RELAY_TEST_PODMAN") != "1" {
		t.Skip("requires local Podman and Alpine")
	}
	t.Setenv("RELAY_ENGINE", "podman")
	ctx := t.Context()
	id := fmt.Sprintf("test-pod-%d", time.Now().UnixNano())
	m, err := New(Config{ID: id, Project: t.TempDir(), Image: id + ":test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELAY_PODMAN_RELABEL", "")
	dir := t.TempDir()
	if err = os.MkdirAll(filepath.Join(dir, "deploy/worker"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		"deploy/worker/Dockerfile": `FROM docker.io/library/alpine:latest
COPY start.sh /usr/local/bin/start.sh
ENV HOME=/home/relay DISPLAY=:99 HTTPS_PROXY=http://127.0.0.1:3128 HTTP_PROXY=http://127.0.0.1:3128 NO_PROXY=127.0.0.1,localhost
WORKDIR /workspace
ENTRYPOINT ["/usr/local/bin/start.sh"]
`,
		"start.sh": "#!/bin/sh\nexec sleep 90\n",
	} {
		if err = os.WriteFile(filepath.Join(dir, path), []byte(data), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err = m.Build(ctx, dir); err != nil {
		t.Fatal("build", err)
	}
	defer m.run(ctx, "image", "rm", m.Config.Image)
	defer m.run(ctx, "volume", "rm", name(m.Config)+"-home")
	defer m.run(ctx, "rm", "-t", "0", "-f", name(m.Config))
	if os.Getenv("RELAY_TEST_SELINUX") == "1" {
		err = m.Create(ctx)
		if !errors.Is(err, ErrProjectAccess) {
			t.Fatalf("expected SELinux denial, got %v", err)
		}
		if _, inspectErr := m.inspectContainer(ctx); inspectErr == nil {
			t.Fatal("failed container left behind", err)
		}
		if _, err := m.run(ctx, "volume", "inspect", name(m.Config)+"-home"); err != nil {
			t.Fatal("home lost", err)
		}
	}
	t.Setenv("RELAY_PODMAN_RELABEL", m.Config.Project)
	for i := 0; i < 2; i++ {
		if err = m.Create(ctx); err != nil {
			// This disposable fixture has a fixed entrypoint and no credentials.
			details, _ := m.run(ctx, "inspect", "--format", "{{json .Config.Entrypoint}} {{json .HostConfig.Tmpfs}} {{.HostConfig.UsernsMode}} {{.HostConfig.PidMode}} {{.HostConfig.IpcMode}} {{json .EffectiveCaps}} {{json .BoundingCaps}} {{json .HostConfig.CapDrop}}", name(m.Config))
			t.Fatalf("create: %v; isolation fields: %s", err, details)
		}
		if err = m.Inspect(ctx); err != nil {
			t.Fatal(err)
		}
		if out, err := m.command(ctx, "exec", name(m.Config), "sh", "-c", "ls -ld /workspace /home/relay; touch /workspace/test /home/relay/test").CombinedOutput(); err != nil {
			t.Fatal("write", err, string(out))
		}
		if _, err = m.run(ctx, "stop", "-t", "0", name(m.Config)); err != nil {
			t.Fatal("stop", err)
		}
	}
}
