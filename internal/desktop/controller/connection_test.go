package controller

import (
	"errors"
	"os"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/remote"
	"strings"
	"testing"
)

func TestSavedConnectionGuards(t *testing.T) {
	ctx := t.Context()
	c := New(nil, nil)
	c.store = profile.New(t.TempDir(), nil)
	c.profileID = "saved"
	creds := remote.Credentials{Host: "localhost", User: "alice", Port: 22, PrivateKey: "invalid"}
	dep := remote.Deployment{ID: "saved", Mode: "api"}
	if err := c.Connect(ctx, creds, dep); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	p := profile.Settings{ID: "saved", Mode: "api", Host: "localhost", User: "bob", Port: 22, Fingerprint: "original"}
	if err := c.store.Save(p); err != nil {
		t.Fatal(err)
	}
	if err := c.Connect(ctx, creds, dep); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatal(err)
	}
	creds.User = p.User
	if err := c.Connect(ctx, creds, dep); err == nil || c.credentials.Fingerprint != "original" {
		t.Fatalf("stored fingerprint: %v", err)
	}
	c.pending = &remote.HostKeyError{Fingerprint: "new", Changed: true}
	c.state = "trust-required"
	if err := c.Trust(ctx, "wrong"); err == nil || !c.Status().Changed || c.Status().Fingerprint != "new" {
		t.Fatal("lost pending key")
	}
	if err := c.ConfigureSession("invalid"); err == nil {
		t.Fatal("changed session while pending")
	}
	if err := c.Trust(ctx, "new"); err == nil || c.Status().State != "disconnected" || c.credentials.Fingerprint != "new" || c.pending != nil {
		t.Fatal("invalid credentials after trust")
	}
	if err := c.Reconnect(ctx); err == nil || c.Status().State != "disconnected" {
		t.Fatal("invalid reconnect")
	}
	if _, err := c.Browser(ctx); err == nil {
		t.Fatal("browser without session")
	}
}

func TestControllerRejectsOverlappingOperations(t *testing.T) {
	c := New(nil, nil)
	ctx := t.Context()
	c.op.Lock()
	defer c.op.Unlock()
	for name, fn := range map[string]func() error{
		"configure":  func() error { return c.ConfigureSession("") },
		"prepare":    func() error { return c.PrepareSession("") },
		"save":       func() error { return c.SaveProfile(nil, true) },
		"checkpoint": func() error { return c.ConfigureCheckpoint(nil, true) },
		"connect":    func() error { return c.Connect(ctx, remote.Credentials{}, remote.Deployment{}) },
		"reconnect":  func() error { return c.Reconnect(ctx) },
		"disconnect": func() error { return c.Disconnect(ctx) },
		"trust":      func() error { return c.Trust(ctx, "") },
		"install":    func() error { return c.Install(ctx) },
		"launch":     func() error { return c.Launch(ctx, "new", false, nil, nil, nil) },
	} {
		if err := fn(); err == nil || !strings.Contains(err.Error(), "in progress") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
