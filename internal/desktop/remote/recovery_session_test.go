package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// The loopback peer returns scripted responses and never executes commands.
func recoveryPeer(t *testing.T, probeStatus uint32, reply func(ssh.Channel, string)) *Client {
	t.Helper()
	return recoveryPeerWithDrop(t, probeStatus, func(ch ssh.Channel, cmd string, _ func() error) { reply(ch, cmd) })
}

func recoveryPeerWithDrop(t *testing.T, probeStatus uint32, reply func(ssh.Channel, string, func() error)) *Client {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		server, channels, requests, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for next := range channels {
			ch, reqs, err := next.Accept()
			if err != nil {
				return
			}
			for req := range reqs {
				var msg struct{ Command string }
				if req.Type != "exec" || ssh.Unmarshal(req.Payload, &msg) != nil {
					req.Reply(false, nil)
					continue
				}
				req.Reply(true, nil)
				var status uint32
				if strings.Contains(msg.Command, "sudo -n true") {
					status = probeStatus
				} else {
					reply(ch, msg.Command, conn.Close)
				}
				ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				break
			}
			ch.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, Credentials{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "test", Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Close()
		deadline := time.After(3 * time.Second)
		for _, done := range []<-chan struct{}{finished, c.Done()} {
			select {
			case <-done:
			case <-deadline:
				t.Fatal("SSH transport did not stop")
			}
		}
	})
	return c
}

func TestRecoverySessionReuse(t *testing.T) {
	token := strings.Repeat("a", 64)
	c := recoveryPeer(t, 0, func(ch ssh.Channel, cmd string) {
		input, err := io.ReadAll(ch)
		if err != nil || string(input) != "fixture\n" {
			t.Errorf("unexpected profile input: %v", err)
		}
		switch {
		case strings.Contains(cmd, "TUNNEL_TOKEN"):
			io.WriteString(ch, "MODE=subscription\nTUNNEL_TOKEN="+token+"\n")
		case strings.Contains(cmd, "docker logs"):
			io.WriteString(ch, `{"time":"2026-01-01T01:00:00+01:00","msg":"request","status":200,"duration_ms":7,"url":"private"}`)
		case strings.Contains(cmd, "personal-relay.version"):
			io.WriteString(ch, ServerVersion+"\n")
		default:
			t.Error("unexpected command")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 3 {
		mode, tunnel, gateway, err := c.RecoverTokens(ctx, "fixture")
		if err != nil || mode != "subscription" || tunnel != token || gateway != "" {
			t.Fatalf("recovery failed: %v", err)
		}
		if version, err := c.ServerRelease(ctx, "fixture"); err != nil || version != ServerVersion {
			t.Fatalf("release: %q %v", version, err)
		}
		logs, err := c.ServerLogs(ctx, "fixture")
		if err != nil || len(logs) != 1 || logs[0] != "2026-01-01T00:00:00Z request HTTP 200 (7 ms)" {
			t.Fatalf("log summary: %v %v", logs, err)
		}
	}
}

func TestRecoverySudoPrompt(t *testing.T) {
	c := recoveryPeer(t, 1, func(ch ssh.Channel, cmd string) {
		input, err := io.ReadAll(ch)
		if err != nil || string(input) != "fixture-password\nfixture\n" || !strings.Contains(cmd, "sudo -S") || strings.Contains(cmd, "fixture-password") {
			t.Error("incorrect sudo input routing")
		}
		io.WriteString(ch, Legacy+"\n")
	})
	if _, err := c.ServerRelease(t.Context(), "fixture"); err == nil {
		t.Fatal("expected missing password error")
	}
	c.sudoPassword = "fixture-password"
	if version, err := c.ServerRelease(t.Context(), "fixture"); err != nil || version != Legacy {
		t.Fatalf("retry: %q %v", version, err)
	}
}

func TestCancelRecoverySession(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	c := recoveryPeer(t, 0, func(ch ssh.Channel, _ string) {
		close(started)
		<-release
	})
	defer close(release)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, _, _, err := c.RecoverTokens(ctx, "fixture"); result <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("recovery did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("recovery blocked after cancellation")
	}
}
