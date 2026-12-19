package remote

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"net/http"
	"os"
	"personal-relay/internal/desktop/bridge"
	"strings"
	"testing"
	"time"
)

func TestRejectInvalidDeployment(t *testing.T) {
	c := &Client{}
	for _, d := range []Deployment{{ID: "../escape", Mode: "api"}, {ID: "ok", Mode: "invalid"}, {ID: "ok", Mode: "api", APIPort: -1}} {
		if _, err := c.Provision(context.Background(), d, nil, nil); err == nil {
			t.Fatalf("accepted invalid deployment: %+v", d)
		}
	}
}

func TestUnsafeBundleRejected(t *testing.T) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	_ = w.WriteHeader(&tar.Header{Name: "../escape", Mode: 0600, Size: 1})
	_, _ = w.Write([]byte("x"))
	_ = w.Close()
	_ = z.Close()
	if err := validateBundle(b.Bytes()); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestPinnedHostAndPassword(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_ = pub
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if c.User() == "test" && string(p) == "password" {
			return nil, nil
		}
		return nil, errors.New("bad auth")
	}}
	cfg.PublicKeyCallback = func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == "test" && bytes.Equal(key.Marshal(), signer.PublicKey().Marshal()) {
			return nil, nil
		}
		return nil, errors.New("bad key")
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			n, e := ln.Accept()
			if e != nil {
				return
			}
			go func() {
				s, ch, r, e := ssh.NewServerConn(n, cfg)
				if e != nil {
					n.Close()
					return
				}
				defer s.Close()
				go ssh.DiscardRequests(r)
				for c := range ch {
					c.Reject(ssh.Prohibited, "no channels")
				}
			}()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	creds := Credentials{Host: "127.0.0.1", Port: port, User: "test", Password: "password"}
	_, err = Dial(context.Background(), creds)
	var hk *HostKeyError
	if !errors.As(err, &hk) || hk.Changed || hk.Fingerprint != ssh.FingerprintSHA256(signer.PublicKey()) {
		t.Fatalf("unknown key: %v", err)
	}
	creds.Fingerprint = "SHA256:wrong"
	_, err = Dial(context.Background(), creds)
	if !errors.As(err, &hk) || !hk.Changed {
		t.Fatalf("changed key: %v", err)
	}
	creds.Fingerprint = ssh.FingerprintSHA256(signer.PublicKey())
	c, err := Dial(context.Background(), creds)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	creds.Password = "wrong"
	if _, err = Dial(context.Background(), creds); err == nil {
		t.Fatal("bad password accepted")
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte("passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	creds.Password = ""
	creds.PrivateKey = string(pem.EncodeToMemory(block))
	creds.Passphrase = "passphrase"
	c, err = Dial(context.Background(), creds)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	creds.Passphrase = "wrong"
	if _, err = Dial(context.Background(), creds); err == nil {
		t.Fatal("incorrect passphrase accepted")
	}

}

func TestCancelledHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, e := ln.Accept()
		if e == nil {
			defer c.Close()
			io.Copy(io.Discard, c)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = Dial(ctx, Credentials{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "test"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

func TestAPIProxyReplacesUserCredentials(t *testing.T) {
	client, local := net.Pipe()
	defer client.Close()
	upstream, server := net.Pipe()
	defer server.Close()
	go proxyAPI(local, upstream, "gateway-secret")
	got := make(chan *http.Request, 1)
	go func() {
		r, e := http.ReadRequest(bufio.NewReader(server))
		if e != nil {
			return
		}
		got <- r
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	}()
	go io.WriteString(client, "POST /v1/messages HTTP/1.1\r\nHost: relay\r\nAuthorization: Bearer supplied\r\nX-Api-Key: supplied\r\nContent-Length: 2\r\n\r\n{}")
	req := <-got
	if req.Header.Get("Authorization") != "Bearer gateway-secret" || req.Header.Get("X-Api-Key") != "" {
		t.Fatal("proxy forwarded user credentials")
	}
	response, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if string(body) != "ok" {
		t.Fatalf("response: %q", body)
	}
}
func TestDeadlineConnUnblocksRead(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := &deadlineConn{Conn: a}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
}

func TestAPIClosingClientClosesWaitingUpstream(t *testing.T) {
	client, local := net.Pipe()
	upstream, server := net.Pipe()
	defer server.Close()
	go proxyAPI(local, upstream, "gateway")
	readRequest := make(chan struct{})
	go func() {
		req, e := http.ReadRequest(bufio.NewReader(server))
		if e == nil {
			io.Copy(io.Discard, req.Body)
			req.Body.Close()
		}
		close(readRequest)
	}()
	go io.WriteString(client, "GET /v1/messages HTTP/1.1\r\nHost: relay\r\n\r\n")
	select {
	case <-readRequest:
	case <-time.After(time.Second):
		t.Fatal("request not forwarded")
	}
	client.Close()
	server.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err := server.Read(make([]byte, 1))
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("upstream connection left open")
	}
}

func TestClearingDeadlinePreventsStaleTimer(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := &deadlineConn{Conn: a}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(time.Hour))
	c.mu.Lock()
	generation := c.readGeneration
	c.mu.Unlock()
	c.SetReadDeadline(time.Time{})
	// Model an already-running callback that acquired the lock after the reset.
	c.expire(&c.readGeneration, generation)
	ch := make(chan error, 1)
	go func() { _, e := c.Write([]byte("x")); ch <- e }()
	b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); err != nil {
		t.Fatalf("stale timer closed connection: %v", err)
	}
	if err := <-ch; err != nil {
		t.Fatal(err)
	}
}

func TestCanceledOpenClosesSSHTransport(t *testing.T) {
	for _, kind := range []string{"session", "dial"} {
		t.Run(kind, func(t *testing.T) {
			_, priv, _ := ed25519.GenerateKey(rand.Reader)
			signer, _ := ssh.NewSignerFromKey(priv)
			cfg := &ssh.ServerConfig{NoClientAuth: true}
			cfg.AddHostKey(signer)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			opened := make(chan struct{})
			closed := make(chan struct{})
			go func() {
				raw, e := ln.Accept()
				if e != nil {
					return
				}
				s, ch, req, e := ssh.NewServerConn(raw, cfg)
				if e != nil {
					return
				}
				go ssh.DiscardRequests(req)
				go func() {
					if _, ok := <-ch; ok {
						close(opened)
					}
				}()
				s.Wait()
				close(closed)
			}()
			c, err := Dial(context.Background(), Credentials{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "test", Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				if kind == "session" {
					_, err := c.newSession(ctx)
					done <- err
				} else {
					_, err := c.dialContext(ctx, "127.0.0.1:1")
					done <- err
				}
			}()
			select {
			case <-opened:
			case <-time.After(time.Second):
				t.Fatal("channel not opened")
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
			select {
			case <-closed:
			case <-time.After(300 * time.Millisecond):
				t.Fatal("SSH transport still open after cancellation")
			}
			select {
			case <-c.Done():
			case <-time.After(time.Second):
				t.Fatal("Done not closed after cancellation")
			}

		})
	}
}

func TestProvisionCommitsOnlyAfterExternalVerification(t *testing.T) {
	for _, tc := range []struct{ update, healthy bool }{{false, true}, {false, false}, {true, true}, {true, false}} {
		healthy := tc.healthy
		t.Run(fmt.Sprintf("update=%t/healthy=%t", tc.update, healthy), func(t *testing.T) {
			_, priv, _ := ed25519.GenerateKey(rand.Reader)
			signer, _ := ssh.NewSignerFromKey(priv)
			cfg := &ssh.ServerConfig{NoClientAuth: true}
			cfg.AddHostKey(signer)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			decisions := make(chan string, 1)
			commands := make(chan string, 2)
			go func() {
				raw, e := ln.Accept()
				if e != nil {
					return
				}
				s, chans, req, e := ssh.NewServerConn(raw, cfg)
				if e != nil {
					return
				}
				defer s.Close()
				go ssh.DiscardRequests(req)
				for next := range chans {
					go func(n ssh.NewChannel) {
						ch, requests, e := n.Accept()
						if e != nil {
							return
						}
						defer ch.Close()
						if n.ChannelType() == "direct-tcpip" {
							go ssh.DiscardRequests(requests)
							r := bufio.NewReader(ch)
							for {
								line, e := r.ReadString('\n')
								if e != nil || line == "\r\n" {
									break
								}
							}
							status := "200 OK"
							if !healthy {
								status = "503 Unavailable"
							}
							fmt.Fprintf(ch, "HTTP/1.1 %s\r\nContent-Length: 0\r\n\r\n", status)
							return
						}
						for req := range requests {
							if req.Type != "exec" {
								req.Reply(false, nil)
								continue
							}
							var msg struct{ Command string }
							ssh.Unmarshal(req.Payload, &msg)
							commands <- msg.Command
							req.Reply(true, nil)
							if strings.Contains(msg.Command, "sudo -n true") {
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							}
							r := bufio.NewReader(ch)
							for i := 0; i < 6; i++ {
								line, e := r.ReadString('\n')
								if tc.update && i == 3 && line != "update:both:legacy\n" {
									t.Error("missing update version guard")
								}
								if tc.update && i == 4 {
									env, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
									if decodeErr != nil || bytes.Contains(env, []byte("ANTHROPIC_API_KEY")) || !bytes.Contains(env, []byte("GATEWAY_TOKEN=")) {
										t.Error("invalid update settings")
									}
								}
								if e != nil {
									decisions <- "eof"
									return
								}
							}
							ch.Stderr().Write([]byte("FAKE-SECRET-OUTPUT"))
							io.WriteString(ch, "RELAY_READY\n")
							decision, e := r.ReadString('\n')
							if e != nil {
								decisions <- "eof"
								return
							}
							decisions <- strings.TrimSpace(decision)
							ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							return
						}
					}(next)
				}
			}()
			c, err := Dial(context.Background(), Credentials{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "test", Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			var b bytes.Buffer
			gz := gzip.NewWriter(&b)
			tw := tar.NewWriter(gz)
			tw.WriteHeader(&tar.Header{Name: "Dockerfile", Mode: 0600, Size: 1})
			tw.Write([]byte("x"))
			tw.Close()
			gz.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			var progress []string
			if tc.update {
				info, updateErr := c.Update(ctx, Deployment{ID: "test", Mode: "api", APIPort: 28080, TunnelPort: 28081, TunnelToken: strings.Repeat("a", 64), GatewayToken: strings.Repeat("b", 64), APIKey: "unused"}, b.Bytes(), Legacy)
				err = updateErr
				if healthy && info.Version != ServerVersion {
					t.Error("missing release version")
				}
			} else {
				_, err = c.Provision(ctx, Deployment{ID: "test", Mode: "subscription", TunnelToken: strings.Repeat("a", 64)}, b.Bytes(), func(s string) { progress = append(progress, s) })
			}
			if healthy && err != nil {
				t.Fatalf("healthy: %v", err)
			}
			if !healthy && err == nil {
				t.Fatal("unhealthy accepted")
			}
			select {
			case decision := <-decisions:
				want := "abort"
				if healthy {
					want = "commit"
				}
				if decision != want {
					t.Fatalf("decision %q want %q", decision, want)
				}
			case <-time.After(time.Second):
				t.Fatal("missing decision")
			}
			close(commands)
			for cmd := range commands {
				if strings.Contains(cmd, strings.Repeat("a", 64)) {
					t.Fatal("secret in command")
				}
			}
			if strings.Contains(strings.Join(progress, " "), "FAKE-SECRET-OUTPUT") {
				t.Fatal("remote output leaked")
			}
		})
	}
}

func TestConnectPreservesBytesAfterResponseHeaders(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	gotAuth := make(chan string, 1)
	go func() {
		raw, e := ln.Accept()
		if e != nil {
			return
		}
		s, chans, req, e := ssh.NewServerConn(raw, cfg)
		if e != nil {
			return
		}
		defer s.Close()
		go ssh.DiscardRequests(req)
		for next := range chans {
			ch, requests, e := next.Accept()
			if e != nil {
				return
			}
			go ssh.DiscardRequests(requests)
			r, e := http.ReadRequest(bufio.NewReader(ch))
			if e != nil {
				ch.Close()
				continue
			}
			gotAuth <- r.Header.Get("Proxy-Authorization")
			io.WriteString(ch, "HTTP/1.1 200 Connection Established\r\n\r\nfirst-bytes")
			ch.Close()
		}
	}()
	c, err := Dial(context.Background(), Credentials{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "test", Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	conn, err := c.DialRequest(context.Background(), Info{TunnelPort: 28081}, Deployment{ID: "test", Mode: "subscription", TunnelToken: "secret"}, bridge.Request{Kind: "connect", Target: "example.org:443"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	data, err := io.ReadAll(conn)
	if err != nil || string(data) != "first-bytes" {
		t.Fatalf("buffered bytes %q, %v", data, err)
	}
	if got := <-gotAuth; got != "Basic "+base64.StdEncoding.EncodeToString([]byte("relay:secret")) {
		t.Fatalf("unexpected proxy authentication")
	}
}

func TestAPIClosingClientUnblocksStalledUpstreamWrite(t *testing.T) {
	client, local := net.Pipe()
	upstream, server := net.Pipe()
	defer server.Close()
	conn := &linkedConn{Conn: client, up: upstream}
	done := make(chan struct{})
	go func() { proxyAPI(local, upstream, "gateway"); close(done) }()
	go io.WriteString(conn, "POST /v1/messages HTTP/1.1\r\nHost: relay\r\nContent-Length: 10\r\n\r\n0123456789")
	time.Sleep(20 * time.Millisecond)
	conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("proxy stuck writing to upstream after close")
	}
}

func TestProvisionLocksBeforeDockerBootstrap(t *testing.T) {
	profile := strings.Index(provisionScript, "flock -x 9")
	global := strings.Index(provisionScript, "flock -x 8")
	install := strings.Index(provisionScript, "apt-get update")
	unlock := strings.Index(provisionScript, "flock -u 8")
	ready := strings.Index(provisionScript, "printf 'RELAY_READY")
	commit := strings.Index(provisionScript, "[ \"$decision\" = commit ]")
	if profile < 0 || global < profile || install < global || unlock < install || ready < unlock || commit < ready {
		t.Fatal("profile and shared bootstrap locks must bracket apt before verification")
	}
	if strings.Contains(provisionScript[profile:commit], "flock -u 9") {
		t.Fatal("profile lock released before final verification")
	}
}
