package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"personal-relay/internal/desktop/profile"
)

func TestCLIUsesExistingOwner(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "profiles")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := openCLI(ctx, root, false); !errors.Is(err, errStopped) {
		t.Fatalf("status should not start a server: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- run([]string{"--no-open", "--data-dir", dir}) }()
	var c *cliClient
	for {
		var err error
		c, err = openCLI(ctx, root, false)
		if err == nil {
			break
		}
		if !errors.Is(err, errStopped) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-done:
			t.Fatalf("early exit: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer c.http.CloseIdleConnections()
	s, err := c.status(ctx)
	if err != nil || s.State != "disconnected" {
		t.Fatalf("%+v %v", s, err)
	}
	other, err := openCLI(ctx, root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.http.CloseIdleConnections()
	if _, err = c.status(ctx); err != nil {
		t.Fatal("second CLI rotated session")
	}
	if err = other.request(ctx, "/api/server-logs", map[string]string{"id": "demo"}, nil); err == nil {
		t.Fatal("disconnected logs")
	}
	if err = c.request(ctx, "/api/quit", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err = other.status(ctx); err == nil {
		t.Fatal("stale connection")
	}
}

func TestCLIProfiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	store := profile.New(root, nil)
	for _, id := range []string{"p-01", "p-02"} {
		if err := store.Save(profile.Settings{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := selectProfile(root, ""); err == nil {
		t.Fatal("ambiguous default")
	}
	if err := privateJSON(aliasPath(root, "p-02"), "work"); err != nil {
		t.Fatal(err)
	}
	if err := cliProfile(root, []string{"use", "work"}); err != nil {
		t.Fatal(err)
	}
	if id, err := selectProfile(root, ""); err != nil || id != "p-02" {
		t.Fatal(id, err)
	}
	for _, args := range [][]string{{"profile", "remove", "../bad"}, {"init", "--host", "host", "--mode", "invalid"}, {"server", "other"}, {"connect", "one", "two"}, {"profile", "create", "p-reserved", "--host", "example"}, {"update"}} {
		if runCLI(args, root) == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestCLIPrivateInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCLISecret(path, 3); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("unsafe credential error")
	}
	var out strings.Builder
	if err := writeWindow(&out, "127.0.0.1:5555", "private", true); err != nil || !strings.Contains(out.String(), "/?browser=1#private") {
		t.Fatal("expected browser bootstrap fragment")
	}
}
