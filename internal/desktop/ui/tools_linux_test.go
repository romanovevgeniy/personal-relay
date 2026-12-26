package ui

import (
	"os"
	"path/filepath"
	"personal-relay/internal/desktop/profile"
	"strings"
	"testing"
	"time"
)

func TestDaemonProbe(t *testing.T) {
	docker := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(docker, []byte(`#!/bin/sh
case "$1" in
 context) echo "$TEST_ENDPOINT"; exit "$TEST_CONTEXT_EXIT";;
 info) echo "$TEST_ARCH"; exit "$TEST_INFO_EXIT";;
 *) exit 1;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ host, context, endpoint, arch, contextExit, infoExit, want string }{
		{"", "", "unix:///test", "x86_64", "0", "0", "amd64"},
		{"tcp://test", "local", "unix:///test", "aarch64", "0", "0", "arm64"},
		{"", "", "ssh://test", "amd64", "0", "0", ""},
		{"", "", "unix:///test", "arm64", "1", "0", ""},
		{"unix:///test", "", "", "amd64", "0", "1", ""},
		{"unix:///test", "", "", "other", "0", "0", ""},
	} {
		t.Setenv("DOCKER_HOST", tc.host)
		t.Setenv("DOCKER_CONTEXT", tc.context)
		t.Setenv("TEST_ENDPOINT", tc.endpoint)
		t.Setenv("TEST_ARCH", tc.arch)
		t.Setenv("TEST_CONTEXT_EXIT", tc.contextExit)
		t.Setenv("TEST_INFO_EXIT", tc.infoExit)
		got, err := checkDaemon(t.Context(), docker)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%+v: %s %v", tc, got, err)
		}
	}
}

func TestDesktopTools(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	a := wizardFixture(t)
	wizardRequest(t, a, "/api/pick-project", struct{}{}, 503)
	if StartTerminal("relay", "demo", "new", "api", dir) == nil {
		t.Fatal("missing terminal")
	}
	write := func(name, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("kdialog", "exit 1")
	if _, err := ChooseProject(); err == nil {
		t.Fatal("ignored cancellation")
	}
	write("zenity", `printf '/project name\r\n'`)
	if !strings.Contains(string(wizardRequest(t, a, "/api/pick-project", struct{}{}, 200)), "/project name") {
		t.Fatal("folder path lost")
	}
	for _, terminal := range []string{"kitty", "xterm"} {
		write(terminal, `printf '%s\n' "$@" > "$OUTPUT.tmp" && /bin/mv "$OUTPUT.tmp" "$OUTPUT"`)
		output := filepath.Join(dir, terminal+"-args")
		t.Setenv("OUTPUT", output)
		if StartTerminal("relay", "../demo", "new", "api", dir) == nil {
			t.Fatal("unsafe ID")
		}
		if err := StartTerminal("relay app", "demo", "resume", "api", dir); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			b, err := os.ReadFile(output)
			if err == nil {
				prefix := ""
				if terminal == "xterm" {
					prefix = "-e\n"
				}
				if string(b) != prefix+"relay app\n--terminal\ndemo\nresume\napi\n--profiles-root\n"+dir+"\n" {
					t.Fatalf("argv: %q", b)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestTerminalPreconditions(t *testing.T) {
	args := []string{"--terminal", "demo", "new", "api"}
	store := profile.New(t.TempDir(), nil)
	for _, s := range []*profile.Store{nil, store} {
		if RunTerminal(t.Context(), args, s) == nil {
			t.Fatal("missing profile")
		}
	}
	if err := store.Save(profile.Settings{ID: "demo", Mode: "subscription"}); err != nil {
		t.Fatal(err)
	}
	if err := RunTerminal(t.Context(), args, store); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("mode: %v", err)
	}
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "tcp://test")
	args[3] = "subscription"
	if err := RunTerminal(t.Context(), args, store); err == nil || !strings.Contains(err.Error(), "Docker") {
		t.Fatalf("Docker: %v", err)
	}
	if _, err := WorkerContext(t.Context()); err == nil {
		t.Fatal("remote daemon")
	}
}

func TestLocalPodmanProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "podman")
	if err := os.WriteFile(path, []byte(`#!/bin/sh
[ "$1" = --remote=false ] && [ "$2" = info ] || exit 1
echo "$TEST_INFO"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTAINER_CONNECTION", "")
	for _, tc := range []struct{ info, host, want string }{
		{"amd64 true", "", "amd64"}, {"aarch64 true", "", "arm64"}, {"amd64 false", "", ""}, {"unknown true", "", ""}, {"amd64 true", "ssh://remote", ""},
	} {
		t.Setenv("CONTAINER_HOST", tc.host)
		t.Setenv("TEST_INFO", tc.info)
		arch, err := checkDaemon(t.Context(), path)
		if arch != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%+v: %s %v", tc, arch, err)
		}
	}
}
