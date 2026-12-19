package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type operationTransport func(*http.Request) (*http.Response, error)

func (f operationTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func scriptedOperation(t *testing.T, g *guide, updates ...string) *cliClient {
	t.Helper()
	submitted := false
	transport := operationTransport(func(r *http.Request) (*http.Response, error) {
		body := ""
		code := http.StatusOK
		if !submitted {
			if r.Method != "POST" || r.URL.Path != "/api/connect" {
				t.Fatalf("unexpected start: %s %s", r.Method, r.URL.Path)
			}
			data, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil || string(data) != "{}" {
				t.Fatalf("unexpected request body: %q, %v", data, err)
			}
			submitted = true
			code = http.StatusAccepted
		} else {
			if r.Method != "GET" || r.URL.Path != "/api/status" || len(updates) == 0 {
				t.Fatalf("unexpected poll: %s %s", r.Method, r.URL.Path)
			}
			body, updates = updates[0], updates[1:]
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return &cliClient{guide: g, origin: "http://127.0.0.1", http: &http.Client{Transport: transport}}
}

func TestCLIPollsUntilReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		const busy = `{"operation":{"busy":true,"phase":"connecting"}}`
		c := scriptedOperation(t, &guide{english: true, out: &out}, busy, busy, `{"operation":{"busy":true,"phase":"saving"}}`, `{"state":"ready"}`)
		s, err := c.perform(t.Context(), "connect", nil)
		if err != nil || s.State != "ready" {
			t.Fatalf("final state %q: %v", s.State, err)
		}
		if strings.Count(out.String(), "Checking SSH") != 1 || strings.Count(out.String(), "Saving profile") != 1 {
			t.Fatalf("progress: %q", out.String())
		}
	})
}

func TestCLICancelWhilePolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		c := scriptedOperation(t, &guide{out: io.Discard}, `{"operation":{"busy":true,"phase":"connecting"}}`)
		s, err := c.perform(ctx, "connect", nil)
		if !errors.Is(err, context.DeadlineExceeded) || !s.Operation.Busy {
			t.Fatalf("lost pending state: %+v %v", s, err)
		}
	})
}

func TestCLIOperationOutcomes(t *testing.T) {
	for phase, want := range map[string]string{"connecting": "SSH address", "reconnecting": "SSH address", "building": "disk space", "installing": "Ubuntu", "saving": "credential store", "other": "saved profile"} {
		t.Run(phase, func(t *testing.T) {
			c := scriptedOperation(t, &guide{english: true}, `{"operation":{"phase":"`+phase+`","error":"fixture"}}`)
			_, err := c.perform(t.Context(), "connect", nil)
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "fixture") {
				t.Fatalf("unexpected guidance: %v", err)
			}
		})
	}
	c := scriptedOperation(t, &guide{}, `{"operation":{"error":"Операция остановлена."}}`)
	if _, err := c.perform(t.Context(), "connect", nil); err == nil || err.Error() != "Операция остановлена." {
		t.Fatalf("Russian message: %v", err)
	}
	c = scriptedOperation(t, nil, `{"state":"trust-required","fingerprint":"test","operation":{"error":"pending"}}`)
	if s, err := c.perform(t.Context(), "connect", nil); err != nil || s.Fingerprint != "test" {
		t.Fatalf("trust prompt: %+v %v", s, err)
	}
}

func TestCLIStoppedCommands(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	for _, args := range [][]string{{"status", "--json"}, {"server", "status"}, {"disconnect"}, {"quit"}, {"--version"}} {
		if err := runCLI(args, root); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"server", "logs"}, {"server", "update"}, {"cancel"}, {"claude", "--resume", "--mode", "api"}} {
		if err := runCLI(args, root); !errors.Is(err, errStopped) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestCLIReadyMenuLeavesConnection(t *testing.T) {
	var out bytes.Buffer
	g := guide{english: true, in: bufio.NewReader(strings.NewReader("5\n")), out: &out}
	status := cliStatus{State: "ready", ID: "work", Mode: "both", ServerVersion: "1.0.0", BundleVersion: "1.1.0", CanUpdate: true}
	if err := g.ready(t.TempDir(), status); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"work", "1.0.0", "Update server to 1.1.0", "Leave connected and exit"} {
		if !strings.Contains(out.String(), text) {
			t.Errorf("missing %q in menu", text)
		}
	}
}
