package remote

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"net/http"
	"os"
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
