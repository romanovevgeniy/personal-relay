package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"personal-relay/internal/desktop/profile"
	workerruntime "personal-relay/internal/desktop/runtime"
)

func TestStatusDoesNotExposeCredentials(t *testing.T) {
	app := NewApp(profile.New(filepath.Join(t.TempDir(), "profiles"), nil), nil, nil)
	app.op.mu.Lock()
	app.op.state.Error = operationError("connecting")
	app.op.mu.Unlock()
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("GET", "/api/status", nil))
	var data map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"password", "privateKey", "apiKey", "token"} {
		if strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(key)) {
			t.Fatal("sensitive field", key)
		}
	}
}
func TestUnknownInputRejected(t *testing.T) {
	app := NewApp(profile.New(filepath.Join(t.TempDir(), "profiles"), nil), nil, nil)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/connect", bytes.NewBufferString(`{"unknown":"secret"}`)))
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestQuitCancelsAndWaitsBeforeCallback(t *testing.T) {
	app := NewApp(profile.New(filepath.Join(t.TempDir(), "profiles"), nil), nil, nil)
	started := make(chan struct{})
	finished := make(chan struct{})
	called := make(chan struct{})
	app.quit = func() {
		select {
		case <-finished:
			close(called)
		default:
			t.Error("quit before operation stopped")
		}
	}
	if err := app.op.start("installing", func(ctx context.Context) error { close(started); <-ctx.Done(); close(finished); return ctx.Err() }); err != nil {
		t.Fatal(err)
	}
	<-started
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("POST", "/api/quit", strings.NewReader(`{}`)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("quit not called")
	}
}

type recoveryFixture struct {
	calls    []string
	fail     bool
	failSave bool
}

func (f *recoveryFixture) Recover(context.Context) error {
	f.calls = append(f.calls, "recover")
	if f.fail {
		return errors.New("fixture")
	}
	return nil
}
func (f *recoveryFixture) SaveProfile(_ *profile.Store, memory bool) error {
	if f.failSave {
		return errors.New("save failed")
	}
	if !memory {
		return errors.New("memory choice lost")
	}
	f.calls = append(f.calls, "save")
	return nil
}
func TestReconnectRecoversWithoutProvisioning(t *testing.T) {
	f := &recoveryFixture{}
	if err := recoverConnected(context.Background(), f, nil, true, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.calls, ",") != "recover,save" {
		t.Fatal(f.calls)
	}
	f = &recoveryFixture{fail: true}
	if err := recoverConnected(context.Background(), f, nil, true, nil); err == nil || strings.Join(f.calls, ",") != "recover" {
		t.Fatal("saved after failed recovery", f.calls, err)
	}
}

func TestCredentialsDefaultToMemoryWithoutExplicitChoice(t *testing.T) {
	for _, tc := range []struct {
		json string
		want bool
	}{{`{}`, true}, {`{"memoryOnly":true}`, true}, {`{"memoryOnly":false}`, false}} {
		var input connectInput
		if err := json.Unmarshal([]byte(tc.json), &input); err != nil {
			t.Fatal(err)
		}
		if got := input.memoryOnly(); got != tc.want {
			t.Errorf("%s: %v", tc.json, got)
		}
	}
}

func TestSavePolicyUpdatesOnlyAfterSuccessfulSave(t *testing.T) {
	a := NewApp(nil, nil, nil)
	a.memoryOnly = false
	fixture := &recoveryFixture{}
	if err := a.savePolicy(fixture, true); err != nil || !a.memoryOnly {
		t.Fatalf("memory policy not applied: %v", err)
	}
	fixture.failSave = true
	if err := a.savePolicy(fixture, false); err == nil || !a.memoryOnly {
		t.Fatal("failed save changed policy")
	}
}

type unavailableReadVault struct{ deletes int }

func (*unavailableReadVault) Get(string) (string, error) { return "", errors.New("temporarily locked") }
func (*unavailableReadVault) Set(string, string) error   { return nil }
func (v *unavailableReadVault) Delete(string) error      { v.deletes++; return nil }
func TestVaultReadFailureDoesNotChangeReconnectPolicy(t *testing.T) {
	vault := &unavailableReadVault{}
	store := profile.New(t.TempDir(), vault)
	p := profile.Settings{ID: "vault-policy", Project: t.TempDir(), Image: "worker:test", SessionID: "d33e23d3-93e0-4421-a4a6-931dfe170681", Host: "server", User: "owner", Port: 22, Mode: "subscription", SecretStorage: "vault"}
	if e := store.Save(p); e != nil {
		t.Fatal(e)
	}
	app := NewApp(store, nil, nil)
	m, e := workerruntime.New(workerruntime.Config{ID: p.ID, Project: p.Project, Image: p.Image})
	if e != nil {
		t.Fatal(e)
	}
	p.Project = m.Config.Project
	if e = store.Save(p); e != nil {
		t.Fatal(e)
	}
	_, needs, e := app.restoreProfile(context.Background(), p, m)
	if e != nil || !needs {
		t.Fatalf("expected credential re-entry: %v", e)
	}
	if !app.needsCredentials || app.memoryOnly {
		t.Fatal("temporary read failure changed explicit vault policy")
	}
	if vault.deletes != 0 {
		t.Fatal("vault secret deleted")
	}
	after, e := store.Load(p.ID)
	if e != nil || after.SecretStorage != "vault" {
		t.Fatalf("policy changed %+v %v", after, e)
	}
}

func TestCLICredentialsCannotSwitchSavedTarget(t *testing.T) {
	app := NewApp(nil, nil, nil)
	app.restored = true
	app.id = "first"
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("POST", "/api/connect", strings.NewReader(`{"targetID":"second","password":"private"}`)))
	if w.Code != 400 || app.op.snapshot().Busy || strings.Contains(w.Body.String(), "private") {
		t.Fatal("wrong target accepted")
	}
}
