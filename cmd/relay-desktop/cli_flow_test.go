package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	"personal-relay/internal/desktop/profile"
)

type cliStep struct {
	action string
	fields map[string]any
	status string
}

// Exercise the real owner lock, one-use files and CLI HTTP client.
func cliFixture(t *testing.T, status string, steps ...cliStep) string {
	t.Helper()
	dir := t.TempDir()
	owner, err := acquireOwner(dir)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/bootstrap" {
			fmt.Fprint(w, `{"csrf":"fixture"}`)
			return
		}
		if r.Header.Get("X-CSRF-Token") != "fixture" {
			t.Error("missing session token")
		}
		if r.URL.Path == "/api/status" && r.Method == "GET" {
			fmt.Fprint(w, status)
			return
		}
		if len(steps) == 0 || r.Method != "POST" || r.URL.Path != "/api/"+steps[0].action {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		step := steps[0]
		steps = steps[1:]
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		for k, v := range step.fields {
			if body[k] != v {
				t.Errorf("%s: wrong %s", step.action, k)
			}
		}
		if step.action == "server-logs" {
			fmt.Fprint(w, `["fixture"]`)
			return
		}
		status = step.status
	}))
	done := make(chan struct{})
	go func() {
		defer close(done)
		owner.serve(t.Context(), func(path string) error {
			var b bytes.Buffer
			if err := writeBootstrapContents(&b, srv.Listener.Addr().String(), strings.Repeat("a", 43)); err != nil {
				return err
			}
			return os.WriteFile(path, b.Bytes(), 0600)
		})
	}()
	t.Cleanup(func() {
		<-done
		owner.Close()
		srv.Close()
		if len(steps) > 0 {
			t.Errorf("missing %s", steps[0].action)
		}
	})
	return filepath.Join(dir, "profiles")
}

func TestGuidedInstallRetriesAndTrusts(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	raw := pem.EncodeToMemory(block)
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	api := filepath.Join(dir, "api")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(api, []byte(" fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fields := map[string]any{"host": "test.invalid", "port": float64(22), "user": "alice", "privateKey": string(raw), "apiKey": "fixture", "memoryOnly": true, "mode": "both"}
	root := cliFixture(t, `{"state":"disconnected","assetsReady":true}`,
		cliStep{"connect", fields, `{"state":"disconnected","operation":{"phase":"connecting","error":"failed"}}`},
		cliStep{"connect", fields, `{"state":"trust-required","id":"p-01","changed":true,"fingerprint":"test-print"}`},
		cliStep{"trust", map[string]any{"fingerprint": "test-print", "id": "p-01"}, `{"state":"connected","id":"p-01"}`},
		cliStep{"install", map[string]any{"id": "p-01"}, `{"state":"ready","id":"p-01"}`})
	login := "2\n" + path + "\n1\n1\n"
	g, out := testGuide(login + "1\n" + login + "yes\nyes\n")
	g.english = true
	err = guidedSetup(t.Context(), root, []string{"--host", "test.invalid", "--user", "alice", "--mode", "both", "--api-key-file", api, "--name", "work"}, true, g)
	if err != nil || cliAlias(root, "p-01") != "work" || !strings.Contains(out.String(), "Profile ready") || strings.Contains(out.String(), "PRIVATE KEY") {
		t.Fatalf("install: %v", err)
	}
}

func TestGuidedReconnect(t *testing.T) {
	for _, tc := range []struct{ status, want string }{
		{`{"state":"ready","id":"p-01"}`, ""},
		{`{"state":"ready","id":"p-02"}`, "not ready"},
		{`{"state":"trust-required","fingerprint":"fp"}`, errMenuExit.Error()},
		{`{"state":"disconnected","needsCredentials":true}`, "private SSH key"},
	} {
		root := cliFixture(t, `{"state":"disconnected"}`, cliStep{"reconnect", map[string]any{"id": "p-01"}, tc.status})
		if err := profile.New(root, nil).Save(profile.Settings{ID: "p-01", User: "root"}); err != nil {
			t.Fatal(err)
		}
		bad := filepath.Join(filepath.Dir(root), "bad")
		if err := os.WriteFile(bad, []byte("invalid"), 0600); err != nil {
			t.Fatal(err)
		}
		input := "no\n"
		if strings.Contains(tc.status, "needsCredentials") {
			input = "2\n" + bad + "\n"
		}
		g, _ := testGuide(input)
		g.english = true
		err := guidedSetup(t.Context(), root, nil, false, g)
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.status, err)
		}
	}
}

func nonInteractiveCLI(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

func TestCLIReadyCommands(t *testing.T) {
	nonInteractiveCLI(t)
	root := cliFixture(t, `{"state":"ready","id":"p-01","mode":"both","serverVersion":"1","bundleVersion":"2","canUpdate":true}`,
		cliStep{"server-logs", map[string]any{"id": "p-01"}, ""},
		cliStep{"disconnect", nil, `{"state":"disconnected"}`},
		cliStep{"cancel", nil, `{"state":"disconnected"}`}, cliStep{"quit", nil, ""})
	g, out := testGuide("6\n2\n5\n")
	if err := g.home(root, false); err != nil || !strings.Contains(out.String(), "Update server to 2") {
		t.Fatalf("menu: %v %s", err, out)
	}
	for _, tc := range []struct{ args, want string }{
		{"server status", ""}, {"server logs", ""}, {"server update", "interactive"}, {"claude --resume --mode api", "interactive"}, {"disconnect", ""}, {"disconnect", ""}, {"server logs", "ready"}, {"cancel", ""}, {"quit", ""},
	} {
		err := runCLI(strings.Fields(tc.args), root)
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.args, err)
		}
	}
}

func TestCLIInputBoundaries(t *testing.T) {
	nonInteractiveCLI(t)
	dir := t.TempDir()
	root := filepath.Join(dir, "profiles")
	if _, err := hiddenCLI("secret"); err == nil {
		t.Fatal("accepted non-terminal")
	}
	for _, args := range []string{"setup", "server", "server bad", "server install --host x --port 0", "connect one two", "connect missing", "init --bad", "profile create p-reserved --host x", "init --host x --project missing-dir", "profile use missing", "profile", "update", "update --source .", "version extra", "claude --bad", "status extra", "--bad", "bad"} {
		if err := runCLI(strings.Fields(args), root); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	for _, args := range []string{"", "--help", "--version", "quit", "disconnect"} {
		if err := runCLI(strings.Fields(args), root); err != nil {
			t.Error(err)
		}
	}
	path := filepath.Join(dir, "secret")
	for _, s := range []string{"", "123", "1234"} {
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := readCLISecret(path, 3)
		if (err == nil) != (s == "123") || err == nil && got != s {
			t.Errorf("length %d: %v", len(s), err)
		}
	}
	g, out := testGuide("2\n2\n3\n")
	if err := g.home(root, false); err != nil || !strings.Contains(out.String(), "Set up a new server") {
		t.Fatalf("language: %v", err)
	}
	g, _ = testGuide("2\n" + dir + "\n/q\n")
	if _, _, _, err := g.login("root", true); !errors.Is(err, errMenuExit) {
		t.Fatal(err)
	}
}

func TestProfileMenuAndRemovalGuards(t *testing.T) {
	nonInteractiveCLI(t)
	t.Setenv("DOCKER_HOST", "tcp://test.invalid")
	t.Setenv("DOCKER_CONTEXT", "")
	dir := t.TempDir()
	root := filepath.Join(dir, "profiles")
	store := profile.New(root, nil)
	for _, id := range []string{"p-01", "p-02"} {
		if err := store.Save(profile.Settings{ID: id, SecretStorage: "memory"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := privateJSON(aliasPath(root, "p-01"), "demo"); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"profile use demo", "profile list"} {
		if err := runCLI(append([]string{"--data-dir", dir}, strings.Fields(args)...), ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range []string{"profile remove demo", "profile bad demo", "profile create demo --host example.org", "doctor", "init --host example.org"} {
		if err := runCLI(strings.Fields(args), root); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	g, out := testGuide("1\n")
	g.english = true
	if err := g.home(root, false); err == nil || !strings.Contains(out.String(), "Connect demo") || !strings.Contains(err.Error(), "Docker") {
		t.Fatalf("preflight: %v %s", err, out)
	}
	owner, err := acquireOwner(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err = cliProfile(root, []string{"remove", "demo"}); err == nil || !strings.Contains(err.Error(), "quit Relay") {
		t.Fatal(err)
	}
	if id, err := selectProfile(root, ""); err != nil || id != "p-01" {
		t.Fatalf("lost default: %s %v", id, err)
	}
}

func TestGuideBusyAndIncompleteSetup(t *testing.T) {
	root := cliFixture(t, `{"state":"disconnected","operation":{"busy":true,"phase":"building"}}`)
	g, out := testGuide("")
	g.english = true
	if err := g.home(root, false); err != nil || !strings.Contains(out.String(), "Building the local container") {
		t.Fatal(err, out)
	}
	if err := guidedSetup(t.Context(), root, []string{"--host", "example.org"}, true, g); err == nil || !strings.Contains(err.Error(), "active") {
		t.Fatal(err)
	}
	root = cliFixture(t, `{"state":"connected"}`, cliStep{"disconnect", nil, `{"state":"disconnected"}`})
	g, _ = testGuide("yes\n3\n")
	if err := g.home(root, false); err != nil {
		t.Fatal(err)
	}
	if err := guidedSetup(t.Context(), root, []string{"--host", "example.org"}, true, g); err == nil || !strings.Contains(err.Error(), "assets") {
		t.Fatal(err)
	}
}

func TestReadyMenuActions(t *testing.T) {
	nonInteractiveCLI(t)
	root := cliFixture(t, `{"state":"ready","mode":"both","id":"p-01","canUpdate":true,"bundleVersion":"2"}`, cliStep{"disconnect", nil, `{"state":"disconnected"}`})
	for _, tc := range []struct{ input, want string }{{"2\n2\n", "interactive"}, {"7\n", "interactive"}, {"4\n", ""}} {
		g, _ := testGuide(tc.input)
		err := g.home(root, false)
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("input %q: %v", tc.input, err)
		}
	}
}
