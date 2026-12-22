package ui

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"personal-relay/internal/desktop/profile"
)

func wizardFixture(t *testing.T) *App {
	t.Helper()
	root := t.TempDir()
	a := NewApp(profile.New(root, nil), []byte("fixture"), nil)
	a.ProfilesRoot = root
	a.checkDocker = func(context.Context) (string, error) { return "amd64", nil }
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := a.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return a
}

func wizardRequest(t *testing.T, a *App, path string, input any, want int) []byte {
	t.Helper()
	method := http.MethodGet
	var body bytes.Buffer
	if input != nil {
		method = http.MethodPost
		if err := json.NewEncoder(&body).Encode(input); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest(method, path, &body))
	if w.Code != want {
		t.Fatalf("%s returned %d, want %d", path, w.Code, want)
	}
	if w.Code == http.StatusAccepted {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := a.op.wait(ctx); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return w.Body.Bytes()
}

func wizardStatus(t *testing.T, a *App) PublicStatus {
	t.Helper()
	raw := wizardRequest(t, a, "/api/status", nil, 200)
	if bytes.Contains(raw, []byte("fixture-private")) {
		t.Fatal("private diagnostic in status")
	}
	var status PublicStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatal(err)
	}
	if status.Operation.Busy {
		t.Fatal("operation still running")
	}
	return status
}

func TestWizardDockerRetry(t *testing.T) {
	a := wizardFixture(t)
	a.checkDocker = func(context.Context) (string, error) { return "", errors.New("fixture-private") }
	wizardRequest(t, a, "/api/check", struct{}{}, 202)
	if s := wizardStatus(t, a); s.Operation.Phase != "checking" || s.Operation.Error == "" {
		t.Fatal("missing Docker failure")
	}
	a.checkDocker = func(context.Context) (string, error) { return "amd64", nil }
	wizardRequest(t, a, "/api/check", struct{}{}, 202)
	if s := wizardStatus(t, a); s.Operation.Error != "" {
		t.Fatal("stale Docker failure")
	}
}

func TestWizardProfilesAndReconnect(t *testing.T) {
	a := wizardFixture(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := profile.Settings{ID: "saved", Project: project, Image: "worker:test", SessionID: "d33e23d3-93e0-4421-a4a6-931dfe170681", Mode: "subscription", Host: "server.test", Port: 22, User: "owner", SecretStorage: "memory"}
	if err := a.store.Save(p); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"broken.json", "invalid id.json", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(a.ProfilesRoot, name), []byte("fixture-private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(a.ProfilesRoot, "folder.json"), 0700); err != nil {
		t.Fatal(err)
	}
	var profiles []profile.Settings
	raw := wizardRequest(t, a, "/api/profiles", nil, 200)
	if err := json.Unmarshal(raw, &profiles); err != nil || len(profiles) != 1 || profiles[0].ID != p.ID {
		t.Fatalf("profiles: %d, %v", len(profiles), err)
	}
	wizardRequest(t, a, "/api/reconnect", idInput{ID: p.ID}, 202)
	s := wizardStatus(t, a)
	if s.ID != p.ID || s.Mode != p.Mode || !s.NeedsCredentials || s.Operation.Error != "" || s.State != "disconnected" {
		t.Fatalf("restore: %+v", s)
	}
	wizardRequest(t, a, "/api/reconnect", idInput{ID: "missing"}, 202)
	if s := wizardStatus(t, a); s.Operation.Error == "" || s.ID != p.ID || !s.NeedsCredentials {
		t.Fatalf("failed restore changed selection: %+v", s)
	}
	wizardRequest(t, a, "/api/connect", connectInput{}, 400)
	wizardRequest(t, a, "/api/connect", connectInput{TargetID: &p.ID, PrivateKey: "fixture-private"}, 202)
	if s := wizardStatus(t, a); s.Operation.Error == "" || !s.NeedsCredentials || s.ID != p.ID {
		t.Fatal("failed login changed profile")
	}
	wizardRequest(t, a, "/api/reconnect", idInput{ID: p.ID}, 202)
	if s := wizardStatus(t, a); s.Operation.Error != "" || !s.NeedsCredentials {
		t.Fatal("profile retry failed")
	}
}

func TestWizardDisconnectedActions(t *testing.T) {
	a := wizardFixture(t)
	wizardRequest(t, a, "/browser/", nil, 503)
	wizardRequest(t, a, "/api/unknown", nil, 404)
	for _, tc := range []struct {
		path  string
		input any
	}{
		{"trust", trustInput{Fingerprint: "test"}},
		{"server-logs", idInput{ID: "saved"}},
		{"update", map[string]string{"id": "saved", "version": "legacy"}},
		{"install", idInput{}}, {"save", saveInput{}}, {"disconnect", struct{}{}},
		{"launch", launchInput{Action: "new", Mode: "subscription"}},
		{"prepare-terminal", launchInput{Action: "resume", ID: "saved", Mode: "subscription"}},
		{"reconnect", idInput{ID: "invalid id"}},
		{"connect", connectInput{Host: "server.test", Port: 22, User: "test", Password: "fixture-private", Mode: "api", Project: t.TempDir()}},
	} {
		wizardRequest(t, a, "/api/"+tc.path, tc.input, 400)
	}
	if s := wizardStatus(t, a); s.ID != "" || s.Operation != (operationState{}) {
		t.Fatal("rejected request started work")
	}
}

func TestWizardTrustAndDisconnect(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if string(password) != "fixture-private" {
			return nil, errors.New("unexpected password")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		for attempt := range 2 {
			raw, err := ln.Accept()
			if err != nil {
				done <- err
				return
			}
			raw.SetDeadline(time.Now().Add(10 * time.Second))
			conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
			if err != nil {
				raw.Close()
				if attempt == 0 {
					continue
				}
				done <- err
				return
			}
			if attempt == 0 {
				conn.Close()
				done <- errors.New("unexpected connection before confirmation")
				return
			}
			go ssh.DiscardRequests(requests)
			for ch := range channels {
				ch.Reject(ssh.Prohibited, "fixture")
			}
			conn.Close()
		}
		done <- nil
	}()
	a := wizardFixture(t)
	input := connectInput{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "test", Password: "fixture-private", Mode: "subscription", Project: t.TempDir()}
	wizardRequest(t, a, "/api/connect", input, 202)
	s := wizardStatus(t, a)
	if s.State != "trust-required" || s.Fingerprint != ssh.FingerprintSHA256(signer.PublicKey()) || !strings.HasPrefix(s.ID, "p-") {
		t.Fatalf("first connection: %+v", s)
	}
	wizardRequest(t, a, "/api/trust", trustInput{ID: "other", Fingerprint: s.Fingerprint}, 400)
	wizardRequest(t, a, "/api/trust", trustInput{ID: s.ID, Fingerprint: "wrong"}, 202)
	if got := wizardStatus(t, a); got.State != "trust-required" || got.Operation.Error == "" || got.Fingerprint != s.Fingerprint {
		t.Fatal("lost pending trust request")
	}
	wizardRequest(t, a, "/api/trust", trustInput{ID: s.ID, Fingerprint: s.Fingerprint}, 202)
	if got := wizardStatus(t, a); got.State != "connected" || got.Operation.Error != "" || got.Fingerprint != "" {
		t.Fatalf("confirmation: %+v", got)
	}
	wizardRequest(t, a, "/api/disconnect", struct{}{}, 202)
	if got := wizardStatus(t, a); got.State != "disconnected" || got.Operation.Error != "" {
		t.Fatalf("disconnect: %+v", got)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SSH still connected")
	}
}

func TestWizardDefaultDockerCheck(t *testing.T) {
	// A non-local endpoint fails the preflight before any daemon connection.
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "tcp://docker.invalid:2375")
	a := NewApp(nil, nil, nil)
	wizardRequest(t, a, "/api/check", struct{}{}, 202)
	if s := wizardStatus(t, a); s.Operation.Phase != "checking" || s.Operation.Error == "" {
		t.Fatal("expected a failed Docker preflight")
	}
}

func TestWizardRejectsMalformedActions(t *testing.T) {
	a := wizardFixture(t)
	for _, action := range []string{"connect", "trust", "server-logs", "update", "install", "save", "reconnect", "disconnect", "launch", "prepare-terminal", "cancel", "quit"} {
		wizardRequest(t, a, "/api/"+action, []string{"fixture-private"}, 400)
	}
	wizardRequest(t, a, "/api/unknown", struct{}{}, 404)
	if s := wizardStatus(t, a); s.Operation != (operationState{}) {
		t.Fatal("malformed input started work")
	}
	quit := make(chan struct{})
	a = NewApp(a.store, nil, func() { close(quit) })
	wizardRequest(t, a, "/api/quit", struct{}{}, 200)
	select {
	case <-quit:
	case <-time.After(time.Second):
		t.Fatal("quit callback missing")
	}
	wizardRequest(t, a, "/api/check", struct{}{}, 409)
}

func TestWizardSetupPreconditions(t *testing.T) {
	a := wizardFixture(t)
	empty := ""
	input := connectInput{TargetID: &empty, Host: "localhost", Port: 22, User: "alice", PrivateKey: "invalid", Project: t.TempDir(), Mode: "subscription"}
	a.bundle = nil
	wizardRequest(t, a, "/api/connect", input, 202)
	if s := wizardStatus(t, a); s.Operation.Error == "" || s.ID != "" {
		t.Fatalf("missing bundle: %+v", s)
	}
	a.bundle = []byte("fixture")
	input.Project = filepath.Join(t.TempDir(), "missing")
	wizardRequest(t, a, "/api/connect", input, 202)
	if s := wizardStatus(t, a); s.Operation.Error == "" || s.ID != "" {
		t.Fatalf("missing project: %+v", s)
	}
	a.checkDocker = func(context.Context) (string, error) { return "", errors.New("fixture-private") }
	wizardRequest(t, a, "/api/connect", input, 202)
	if s := wizardStatus(t, a); s.Operation.Error == "" || s.ID != "" {
		t.Fatal("Docker failure ignored")
	}
	wizardRequest(t, a, "/api/reconnect", idInput{ID: "saved"}, 202)
	if s := wizardStatus(t, a); s.Operation.Error == "" || s.ID != "" {
		t.Fatal("Docker failure ignored")
	}
}

func TestOperationDiagnostics(t *testing.T) {
	for phase, part := range map[string]string{"updating": "обновление", "building": "Docker", "installing": "SSH", "starting-worker": "Docker", "attaching": "окружение", "recovering": "соединение", "saving": "паролей", "launching": "терминал", "unknown": "действие"} {
		if !strings.Contains(operationError(phase), part) {
			t.Errorf("unexpected diagnostic for %s", phase)
		}
	}
}
