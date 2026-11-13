package controller

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"personal-relay/internal/desktop/bridge"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/remote"
	workerruntime "personal-relay/internal/desktop/runtime"
	"testing"
)

func TestDisconnectedOperationsFailClosed(t *testing.T) {
	c := New(nil, nil)
	if c.Status().State != "disconnected" {
		t.Fatal(c.Status())
	}
	if err := c.Install(context.Background()); err == nil {
		t.Fatal("installed without SSH")
	}
	if _, err := c.Browser(context.Background()); err == nil {
		t.Fatal("browser without bridge")
	}
	if err := c.Launch(context.Background(), "new", false, nil, nil, nil); err == nil {
		t.Fatal("launch without bridge")
	}
	if err := c.Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestUnknownHostDoesNotBecomeConnected(t *testing.T) {
	c := New(nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := c.Connect(ctx, remote.Credentials{}, remote.Deployment{})
	if err == nil || c.Status().State != "disconnected" {
		t.Fatalf("%v %+v", err, c.Status())
	}
}

type cancelledRemote struct{ closed bool }

func (f *cancelledRemote) Provision(context.Context, remote.Deployment, []byte, func(string)) (remote.Info, error) {
	return remote.Info{}, context.Canceled
}
func (f *cancelledRemote) Verify(context.Context, remote.Info) error { return context.Canceled }
func (f *cancelledRemote) DialRequest(context.Context, remote.Info, remote.Deployment, bridge.Request) (net.Conn, error) {
	return nil, context.Canceled
}
func (f *cancelledRemote) RecoverTokens(context.Context, string) (string, string, string, error) {
	return "", "", "", context.Canceled
}
func (f *cancelledRemote) Close() error { f.closed = true; return nil }
func TestCancelledRemoteForcesDisconnected(t *testing.T) {
	f := &cancelledRemote{}
	c := New(&workerruntime.Manager{}, []byte("bundle"))
	c.client = f
	c.state = "connected"
	e := c.Install(context.Background())
	if e == nil || c.Status().State != "disconnected" || !f.closed {
		t.Fatalf("%v %+v closed=%v", e, c.Status(), f.closed)
	}
}
func TestMemoryOnlyProfileRestoresRedactedSettings(t *testing.T) {
	project := t.TempDir()
	m, e := workerruntime.New(workerruntime.Config{ID: "abc", Project: project, Image: "worker:test"})
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	s := profile.New(root, nil)
	c := New(m, []byte("bundle"))
	c.sessionID = "d33e23d3-93e0-4421-a4a6-931dfe170681"
	c.credentials = remote.Credentials{Host: "server.test", User: "user", Password: "secret-password", Fingerprint: "SHA256:known"}
	c.deployment = remote.Deployment{ID: "abc", Mode: "api", TunnelToken: "secret-token"}
	c.info = remote.Info{APIPort: 28080, TunnelPort: 28081, Version: "1"}
	if e = c.SaveProfile(s, true); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(root, "abc.json"))
	if e != nil || bytes.Contains(b, []byte("secret")) {
		t.Fatalf("settings leaked credential: %s %v", b, e)
	}
	fresh := profile.New(root, nil)
	if _, e = NewStored(m, nil, fresh, "abc", true); e == nil {
		t.Fatal("memory secret persisted across restart")
	}
	restored, e := NewRestored(m, nil, fresh, "abc")
	if e != nil {
		t.Fatal(e)
	}
	if restored.credentials.Fingerprint != "SHA256:known" || restored.info.TunnelPort != 28081 || restored.deployment.Mode != "api" || restored.credentials.Password != "" {
		t.Fatalf("bad restored state: %+v", restored.info)
	}
}
func TestPrepareSessionPersistsWhileReady(t *testing.T) {
	project := t.TempDir()
	m, e := workerruntime.New(workerruntime.Config{ID: "abc", Project: project, Image: "worker:test"})
	if e != nil {
		t.Fatal(e)
	}
	s := profile.New(t.TempDir(), nil)
	c := New(m, nil)
	c.sessionID = "d33e23d3-93e0-4421-a4a6-931dfe170681"
	if e = c.SaveProfile(s, true); e != nil {
		t.Fatal(e)
	}
	c.state = "ready"
	id := "d33e23d3-93e0-4421-a4a6-931dfe170682"
	if e = c.PrepareSession(id); e != nil {
		t.Fatal(e)
	}
	p, e := s.Load("abc")
	if e != nil || p.SessionID != id || c.sessionID != id {
		t.Fatalf("session not saved: %+v %v", p, e)
	}
}
