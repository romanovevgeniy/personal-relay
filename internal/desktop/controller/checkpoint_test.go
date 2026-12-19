package controller

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"personal-relay/internal/desktop/bridge"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/remote"
	workerruntime "personal-relay/internal/desktop/runtime"
	"strings"
	"testing"
)

type checkpointRemote struct {
	store                  *profile.Store
	t                      *testing.T
	provisions, recoveries int
}

func (f *checkpointRemote) Done() <-chan struct{} { return nil }
func (f *checkpointRemote) Close() error          { return nil }
func (f *checkpointRemote) Provision(_ context.Context, d remote.Deployment, _ []byte, _ func(string)) (remote.Info, error) {
	f.provisions++
	p, e := f.store.Load(d.ID)
	if e != nil || p.Stage != "pending" {
		f.t.Fatalf("identity absent before remote side effect: %+v %v", p, e)
	}
	return remote.Info{APIPort: 28080, TunnelPort: 28081, Version: "1"}, nil
}
func (f *checkpointRemote) Verify(context.Context, remote.Info) error {
	p, e := f.store.Load("checkpoint")
	if e != nil || p.Stage != "remote-ready" {
		f.t.Fatalf("confirmed checkpoint absent: %+v %v", p, e)
	}
	return nil
}
func (f *checkpointRemote) RecoverTokens(_ context.Context, id string) (string, string, string, error) {
	f.recoveries++
	if id != "checkpoint" {
		return "", "", "", errors.New("wrong identity")
	}
	return "both", "same-tunnel", "same-gateway", nil
}
func (f *checkpointRemote) DialRequest(context.Context, remote.Info, remote.Deployment, bridge.Request) (net.Conn, error) {
	return nil, errors.New("unused")
}
func TestConfirmedDeploymentCheckpointSurvivesLocalFailureAndRestart(t *testing.T) {
	root := t.TempDir()
	store := profile.New(root, nil)
	m, e := workerruntime.New(workerruntime.Config{ID: "checkpoint", Project: t.TempDir(), Image: "worker:test"})
	if e != nil {
		t.Fatal(e)
	}
	m.Docker = filepath.Join(t.TempDir(), "no-docker")
	c := New(m, []byte("bundle"))
	if err := c.ConfigureSession("d33e23d3-93e0-4421-a4a6-931dfe170681"); err != nil {
		t.Fatal(err)
	}
	c.credentials = remote.Credentials{Host: "server", User: "owner", Port: 22, Fingerprint: "SHA256:pinned", Password: "private-password"}
	c.deployment = remote.Deployment{ID: "checkpoint", Mode: "api", APIKey: "private-api-key", GatewayToken: "same-gateway", TunnelToken: "same-tunnel", APIPort: 28080, TunnelPort: 28081}
	f := &checkpointRemote{store: store, t: t}
	c.client = f
	c.state = "connected"
	if e = c.ConfigureCheckpoint(store, true); e != nil {
		t.Fatal(e)
	}
	if e = c.Install(context.Background()); e == nil {
		t.Fatal("expected local failure")
	}
	p, e := store.Load("checkpoint")
	if e != nil || p.Stage != "remote-ready" {
		t.Fatalf("checkpoint lost %+v %v", p, e)
	}
	b, _ := os.ReadFile(filepath.Join(root, "checkpoint.json"))
	if strings.Contains(string(b), "private-") || strings.Contains(string(b), "same-tunnel") {
		t.Fatal("plaintext secret persisted")
	}
	stored, e := NewStored(m, nil, store, "checkpoint", true)
	if e != nil {
		t.Fatal(e)
	}
	if stored.sessionID != p.SessionID || stored.stage != "remote-ready" || stored.credentials.Password != "private-password" || stored.deployment.TunnelToken != "same-tunnel" || stored.info.APIPort != p.APIPort {
		t.Fatal("in-memory checkpoint lost its connection or session settings")
	}
	other := &workerruntime.Manager{Config: m.Config}
	other.Config.Project = t.TempDir()
	if _, err := NewStored(other, nil, store, "checkpoint", true); err == nil {
		t.Fatal("restored checkpoint for a different project")
	}
	restored, e := NewRestored(m, nil, profile.New(root, nil), "checkpoint")
	if e != nil {
		t.Fatal(e)
	}
	restored.credentials.Password = "reentered"
	restored.client = f
	restored.state = "connected"
	var phases []string
	restored.SetProgress(func(event Event) { phases = append(phases, event.Phase) })
	if e = restored.Recover(context.Background()); e == nil {
		t.Fatal("expected local failure")
	}
	if got := strings.Join(phases, ","); got != "saving,recovering,starting-worker" {
		t.Fatalf("recovery progress: %q", got)
	}
	if f.provisions != 1 || f.recoveries != 1 || restored.deployment.TunnelToken != "same-tunnel" || restored.deployment.APIKey != "" {
		t.Fatalf("recovery reprovisioned or leaked api key: %+v", restored.deployment)
	}
}
func TestCheckpointSaveFailureStopsBeforeProvision(t *testing.T) {
	m, e := workerruntime.New(workerruntime.Config{ID: "checkpoint", Project: t.TempDir(), Image: "worker:test"})
	if e != nil {
		t.Fatal(e)
	}
	badRoot := filepath.Join(t.TempDir(), "file")
	os.WriteFile(badRoot, []byte("not a directory"), 0600)
	store := profile.New(badRoot, nil)
	c := New(m, []byte("bundle"))
	c.sessionID = "d33e23d3-93e0-4421-a4a6-931dfe170681"
	c.deployment = remote.Deployment{ID: "checkpoint"}
	f := &checkpointRemote{store: store, t: t}
	c.client = f
	c.state = "connected"
	if e = c.ConfigureCheckpoint(store, true); e == nil {
		t.Fatal("bad save accepted")
	}
	if f.provisions != 0 {
		t.Fatal("remote side effect before checkpoint")
	}
}

type retryVault struct {
	value           string
	deletes         int
	failRead        bool
	sets, failSetOn int
}

func (v *retryVault) Set(_ string, value string) error {
	v.sets++
	if v.failSetOn == v.sets {
		return errors.New("vault write failed")
	}
	v.value = value
	return nil
}
func (v *retryVault) Get(string) (string, error) {
	if v.failRead {
		return "", errors.New("locked")
	}
	return v.value, nil
}
func (v *retryVault) Delete(string) error { v.deletes++; return nil }
func TestVaultReadFailureSSHReentryRecoveryPreservesPolicy(t *testing.T) {
	vault := &retryVault{}
	store := profile.New(t.TempDir(), vault)
	m, e := workerruntime.New(workerruntime.Config{ID: "checkpoint", Project: t.TempDir(), Image: "worker:test"})
	if e != nil {
		t.Fatal(e)
	}
	m.Docker = filepath.Join(t.TempDir(), "no-docker")
	c := New(m, nil)
	c.sessionID = "d33e23d3-93e0-4421-a4a6-931dfe170681"
	c.stage = "remote-ready"
	c.credentials = remote.Credentials{Host: "server", User: "owner", Port: 22, Fingerprint: "SHA256:pinned", Password: "first"}
	c.deployment = remote.Deployment{ID: "checkpoint", Mode: "api"}
	c.info = remote.Info{Version: "1", APIPort: 28080, TunnelPort: 28081}
	if e = c.SaveProfile(store, false); e != nil {
		t.Fatal(e)
	}
	vault.failRead = true
	if _, e = NewStored(m, nil, store, "checkpoint", false); e == nil {
		t.Fatal("expected temporary read failure")
	}
	restored, e := NewRestored(m, nil, store, "checkpoint")
	if e != nil {
		t.Fatal(e)
	}
	restored.credentials.Password = "reentered"
	restored.client = &checkpointRemote{store: store, t: t}
	restored.state = "connected"
	if e = restored.Recover(context.Background()); e == nil {
		t.Fatal("expected local failure")
	}
	p, e := store.Load("checkpoint")
	if e != nil || p.SecretStorage != "vault" || vault.deletes != 0 {
		t.Fatalf("implicit policy change %+v %v deletes=%d", p, e, vault.deletes)
	}
	if !strings.Contains(vault.value, "reentered") {
		t.Fatal("reentered credentials were not saved to the chosen vault")
	}
}

func TestConfirmedCheckpointSaveFailureRemainsRetryable(t *testing.T) {
	vault := &retryVault{failSetOn: 3}
	store := profile.New(t.TempDir(), vault)
	m, e := workerruntime.New(workerruntime.Config{ID: "checkpoint", Project: t.TempDir(), Image: "worker:test"})
	if e != nil {
		t.Fatal(e)
	}
	m.Docker = filepath.Join(t.TempDir(), "no-docker")
	c := New(m, []byte("bundle"))
	c.sessionID = "d33e23d3-93e0-4421-a4a6-931dfe170681"
	c.credentials = remote.Credentials{Host: "server", User: "owner", Port: 22}
	c.deployment = remote.Deployment{ID: "checkpoint", Mode: "api", APIPort: 28080, TunnelPort: 28081}
	f := &checkpointRemote{store: store, t: t}
	c.client = f
	c.state = "connected"
	if e = c.ConfigureCheckpoint(store, false); e != nil {
		t.Fatal(e)
	}
	if e = c.Install(context.Background()); e == nil {
		t.Fatal("confirmed checkpoint save unexpectedly succeeded")
	}
	p, e := store.Load("checkpoint")
	if e != nil || p.Stage != "pending" || c.Status().State == "ready" || f.provisions != 1 {
		t.Fatalf("identity or failed state lost %+v %v", p, e)
	}
	// A local vault write error after remote commit retries recovery, not Provision.
	vault.failSetOn = 0
	if e = c.Install(context.Background()); e == nil {
		t.Fatal("expected unavailable local Docker")
	}
	p, e = store.Load("checkpoint")
	if e != nil || p.Stage != "remote-ready" || f.provisions != 1 || f.recoveries != 1 {
		t.Fatalf("retry failed %+v %v provisions=%d recoveries=%d", p, e, f.provisions, f.recoveries)
	}
}
