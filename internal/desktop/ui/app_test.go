package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"personal-relay/internal/desktop/profile"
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
