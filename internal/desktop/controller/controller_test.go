package controller

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"personal-relay/internal/desktop/bridge"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/remote"
	workerruntime "personal-relay/internal/desktop/runtime"
	"sync"
	"testing"
	"time"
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

func (f *cancelledRemote) Done() <-chan struct{} { return nil }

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

type streamRemote struct {
	done chan struct{}
	once sync.Once
}

func (f *streamRemote) Done() <-chan struct{} { return f.done }
func (f *streamRemote) Close() error          { f.once.Do(func() { close(f.done) }); return nil }
func (f *streamRemote) Provision(context.Context, remote.Deployment, []byte, func(string)) (remote.Info, error) {
	return remote.Info{}, errors.New("unexpected provision")
}
func (f *streamRemote) Verify(context.Context, remote.Info) error { return nil }
func (f *streamRemote) RecoverTokens(context.Context, string) (string, string, string, error) {
	return "", "", "", errors.New("unexpected recovery")
}
func (f *streamRemote) DialRequest(_ context.Context, _ remote.Info, _ remote.Deployment, r bridge.Request) (net.Conn, error) {
	if r.Target == "nonexistent.invalid:443" {
		return nil, errors.New("destination unavailable")
	}
	a, b := net.Pipe()
	go func() { defer b.Close(); io.Copy(b, b) }()
	return a, nil
}
func TestRejectedConnectKeepsOtherStreamUntilTransportDies(t *testing.T) {
	host, workerConn := net.Pipe()
	worker, e := bridge.New(workerConn, false, func(context.Context, bridge.Request) (net.Conn, error) {
		a, b := net.Pipe()
		go func() { defer b.Close(); io.Copy(b, b) }()
		return a, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	defer worker.Close()
	f := &streamRemote{done: make(chan struct{})}
	c := New(nil, nil)
	c.client = f
	c.state = "connected"
	if e = c.attachStream(context.Background(), f, remote.Info{}, remote.Deployment{}, host); e != nil {
		t.Fatal(e)
	}
	defer c.Disconnect(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	healthy, e := worker.Open(ctx, bridge.Request{Kind: "connect", Target: "healthy.example:443"})
	if e != nil {
		t.Fatal(e)
	}
	defer healthy.Close()
	if _, e = worker.Open(ctx, bridge.Request{Kind: "connect", Target: "nonexistent.invalid:443"}); e == nil {
		t.Fatal("expected denial")
	}
	if c.Status().State != "ready" {
		t.Fatal("request denial closed session")
	}
	healthy.SetDeadline(time.Now().Add(time.Second))
	if _, e = healthy.Write([]byte("still open")); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, len("still open"))
	if _, e = io.ReadFull(healthy, buf); e != nil || string(buf) != "still open" {
		t.Fatalf("healthy stream lost: %q %v", buf, e)
	}
	f.Close()
	select {
	case <-worker.Done():
	case <-time.After(time.Second):
		t.Fatal("bridge survived SSH loss")
	}
	deadline := time.Now().Add(time.Second)
	for c.Status().State != "disconnected" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if c.Status().State != "disconnected" {
		t.Fatal("controller remained ready after SSH loss")
	}
}
func TestInstallAndRecoverRejectAlreadyReady(t *testing.T) {
	f := &cancelledRemote{}
	c := New(&workerruntime.Manager{}, []byte("bundle"))
	c.client = f
	c.state = "ready"
	if e := c.Install(context.Background()); e == nil {
		t.Fatal("install accepted")
	}
	if e := c.Recover(context.Background()); e == nil {
		t.Fatal("recover accepted")
	}
	if f.closed || c.Status().State != "ready" {
		t.Fatal("ready connection was torn down")
	}
}

func TestSSHRequestDenialAndTransportLoss(t *testing.T) {
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	signer, e := ssh.NewSignerFromKey(key)
	if e != nil {
		t.Fatal(e)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	connections := make(chan *ssh.ServerConn, 1)
	slowStarted := make(chan struct{})
	slowFinished := make(chan struct{})
	go func() {
		raw, e := listener.Accept()
		if e != nil {
			return
		}
		sc, ch, req, e := ssh.NewServerConn(raw, cfg)
		if e != nil {
			raw.Close()
			return
		}
		connections <- sc
		go ssh.DiscardRequests(req)
		for incoming := range ch {
			if incoming.ChannelType() != "direct-tcpip" {
				incoming.Reject(ssh.Prohibited, "unsupported")
				continue
			}
			channel, requests, e := incoming.Accept()
			if e != nil {
				continue
			}
			go ssh.DiscardRequests(requests)
			go func() {
				defer channel.Close()
				r := bufio.NewReader(channel)
				request, e := http.ReadRequest(r)
				if e != nil {
					return
				}
				if request.Host == "slow.example:443" {
					close(slowStarted)
					io.Copy(io.Discard, r)
					close(slowFinished)
					return
				}
				if request.Host == "nonexistent.invalid:443" {
					io.WriteString(channel, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
					return
				}
				io.WriteString(channel, "HTTP/1.1 200 Connection Established\r\n\r\n")
				io.Copy(channel, r)
			}()
		}
	}()
	client, e := remote.Dial(context.Background(), remote.Credentials{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, User: "test", Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())})
	if e != nil {
		t.Fatal(e)
	}
	server := <-connections
	defer server.Close()
	host, workerConn := net.Pipe()
	worker, e := bridge.New(workerConn, false, func(context.Context, bridge.Request) (net.Conn, error) {
		a, b := net.Pipe()
		go func() { defer b.Close(); io.Copy(b, b) }()
		return a, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	defer worker.Close()
	c := New(nil, nil)
	c.client = client
	c.state = "connected"
	d := remote.Deployment{ID: "test", Mode: "subscription", TunnelToken: "fixture"}
	if e = c.attachStream(context.Background(), client, remote.Info{TunnelPort: 28081}, d, host); e != nil {
		t.Fatal(e)
	}
	defer c.Disconnect(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	healthy, e := worker.Open(ctx, bridge.Request{Kind: "connect", Target: "healthy.example:443"})
	if e != nil {
		t.Fatal(e)
	}
	defer healthy.Close()
	slowCtx, slowCancel := context.WithCancel(context.Background())
	slowResult := make(chan error, 1)
	go func() {
		conn, err := worker.Open(slowCtx, bridge.Request{Kind: "connect", Target: "slow.example:443"})
		if conn != nil {
			conn.Close()
		}
		slowResult <- err
	}()
	select {
	case <-slowStarted:
	case <-time.After(time.Second):
		t.Fatal("slow CONNECT did not reach SSH server")
	}
	slowCancel()
	if err := <-slowResult; err == nil {
		t.Fatal("canceled CONNECT unexpectedly succeeded")
	}
	select {
	case <-slowFinished:
	case <-time.After(time.Second):
		t.Fatal("canceled CONNECT channel remained open")
	}
	select {
	case <-client.Done():
		t.Fatal("canceled response wait closed SSH transport")
	case <-time.After(250 * time.Millisecond):
	}
	if c.Status().State != "ready" {
		t.Fatal("canceled response wait disconnected controller")
	}
	if _, e = worker.Open(ctx, bridge.Request{Kind: "connect", Target: "nonexistent.invalid:443"}); e == nil {
		t.Fatal("expected rejection")
	}
	if c.Status().State != "ready" {
		t.Fatal("denial disconnected controller")
	}
	healthy.SetDeadline(time.Now().Add(time.Second))
	if _, e = healthy.Write([]byte("healthy")); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 7)
	if _, e = io.ReadFull(healthy, buf); e != nil || string(buf) != "healthy" {
		t.Fatalf("other stream lost: %q %v", buf, e)
	}
	server.Close()
	select {
	case <-client.Done():
	case <-time.After(time.Second):
		t.Fatal("SSH termination not observed")
	}
	select {
	case <-worker.Done():
	case <-time.After(time.Second):
		t.Fatal("bridge remained open after SSH loss")
	}
	deadline := time.Now().Add(time.Second)
	for c.Status().State != "disconnected" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if c.Status().State != "disconnected" {
		t.Fatalf("state: %+v", c.Status())
	}
}
