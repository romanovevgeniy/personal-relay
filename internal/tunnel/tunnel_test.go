package tunnel

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func credential() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("relay:"+testToken))
}
func echoDial(_ context.Context, _ string) (net.Conn, error) {
	a, b := net.Pipe()
	go func() { defer b.Close(); io.Copy(b, b) }()
	return a, nil
}
func newServer(t *testing.T, limit int, lifetime time.Duration, dial func(context.Context, string) (net.Conn, error)) (*Proxy, string) {
	t.Helper()
	p, err := newProxy(Options{Token: testToken, MaxConcurrent: limit, Lifetime: lifetime}, dial)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(p)
	t.Cleanup(func() { p.Close(); s.Close() })
	return p, strings.TrimPrefix(s.URL, "http://")
}
func connect(t *testing.T, addr, method, dst, auth, extra string) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(2 * time.Second))
	host := dst
	if strings.HasPrefix(dst, "http://") {
		host = strings.SplitN(strings.TrimPrefix(dst, "http://"), "/", 2)[0]
	}
	fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: %s\r\n\r\n%s", method, dst, host, auth, extra)
	b := bufio.NewReader(c)
	r, err := http.ReadResponse(b, &http.Request{Method: method})
	if err != nil {
		t.Fatal(err)
	}
	return c, b, r.StatusCode
}
func TestCONNECTAuthAndDestinations(t *testing.T) {
	var calls atomic.Int32
	_, addr := newServer(t, 8, time.Second, func(ctx context.Context, dst string) (net.Conn, error) { calls.Add(1); return echoDial(ctx, dst) })
	for _, tc := range []struct {
		method, dst, auth string
		status            int
	}{
		{"CONNECT", "api.anthropic.com:443", credential(), 200}, {"CONNECT", "claude.ai:443", credential(), 200},
		{"CONNECT", "claude.com:443", credential(), 200}, {"CONNECT", "platform.claude.com:443", credential(), 200},
		{"CONNECT", "api.anthropic.com:443", "", 407}, {"CONNECT", "api.anthropic.com:443", "Basic d3Jvbmc=", 407},
		{"CONNECT", "evil.example:443", credential(), 403}, {"CONNECT", "api.anthropic.com.evil:443", credential(), 403},
		{"CONNECT", "127.0.0.1:443", credential(), 403}, {"CONNECT", "[::1]:443", credential(), 403},
		{"CONNECT", "api.anthropic.com:80", credential(), 403}, {"CONNECT", "API.ANTHROPIC.COM:443", credential(), 200},
		{"GET", "http://api.anthropic.com/", credential(), 405},
	} {
		t.Run(tc.method+tc.dst+tc.auth, func(t *testing.T) {
			c, _, status := connect(t, addr, tc.method, tc.dst, tc.auth, "")
			defer c.Close()
			if status != tc.status {
				t.Fatalf("got %d want %d", status, tc.status)
			}
		})
	}
	if calls.Load() != 5 {
		t.Fatalf("forbidden destination dialed: %d", calls.Load())
	}
}

func TestTunnelPreservesBufferedBytes(t *testing.T) {
	_, addr := newServer(t, 8, time.Second, echoDial)
	initial := "already buffered TLS bytes\x00\xff"
	c, b, status := connect(t, addr, "CONNECT", "api.anthropic.com:443", credential(), initial)
	defer c.Close()
	if status != 200 {
		t.Fatal(status)
	}
	got := make([]byte, len(initial))
	if _, err := io.ReadFull(b, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != initial {
		t.Fatal("lost buffered bytes")
	}
	if _, err := c.Write([]byte("second packet")); err != nil {
		t.Fatal(err)
	}
	got = make([]byte, 13)
	if _, err := io.ReadFull(b, got); err != nil || string(got) != "second packet" {
		t.Fatalf("bad echo %q %v", got, err)
	}
}

func TestTunnelLimitsLifetimeAndClose(t *testing.T) {
	p, addr := newServer(t, 1, 150*time.Millisecond, echoDial)
	c, b, status := connect(t, addr, "CONNECT", "api.anthropic.com:443", credential(), "")
	defer c.Close()
	if status != 200 {
		t.Fatal(status)
	}
	c2, _, status := connect(t, addr, "CONNECT", "api.anthropic.com:443", credential(), "")
	c2.Close()
	if status != 503 {
		t.Fatal("unbounded tunnels")
	}
	if _, err := b.ReadByte(); err == nil {
		t.Fatal("lifetime not bounded")
	}
	deadline := time.Now().Add(time.Second)
	for len(p.slots) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	c3, b3, status := connect(t, addr, "CONNECT", "api.anthropic.com:443", credential(), "")
	defer c3.Close()
	if status != 200 {
		t.Fatalf("slot not released %d", status)
	}
	p.Close()
	if _, err := b3.ReadByte(); err == nil {
		t.Fatal("shutdown left tunnel open")
	}
}

func TestDuplicateProxyAuthRejected(t *testing.T) {
	_, addr := newServer(t, 8, time.Second, echoDial)
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	fmt.Fprintf(c, "CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\nProxy-Authorization: %s\r\nProxy-Authorization: %s\r\n\r\n", credential(), credential())
	r, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 407 {
		t.Fatal("accepted ambiguous credentials")
	}
}

func TestTCPResetReleasesTunnelSlot(t *testing.T) {
	for _, side := range []string{"client", "upstream"} {
		t.Run(side, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			accepted := make(chan *net.TCPConn, 1)
			go func() {
				c, err := listener.Accept()
				if err == nil {
					accepted <- c.(*net.TCPConn)
				}
			}()
			p, addr := newServer(t, 1, 5*time.Second, func(ctx context.Context, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
			})
			client, _, status := connect(t, addr, "CONNECT", "api.anthropic.com:443", credential(), "")
			if status != 200 {
				t.Fatal(status)
			}
			var upstream *net.TCPConn
			select {
			case upstream = <-accepted:
			case <-time.After(time.Second):
				t.Fatal("upstream not accepted")
			}
			defer upstream.Close()
			peer := client.(*net.TCPConn)
			if side == "upstream" {
				peer = upstream
			}
			peer.SetLinger(0)
			peer.Close()
			deadline := time.Now().Add(time.Second)
			for len(p.slots) != 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if len(p.slots) != 0 {
				t.Fatal("reset retained tunnel slot instead of closing both sides")
			}
		})
	}
}

func TestTCPHalfCloseAllowsUpstreamReply(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	result := make(chan string, 1)
	go func() {
		c, err := listener.Accept()
		if err != nil {
			result <- "accept failed"
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		b, err := io.ReadAll(c)
		if err != nil {
			result <- "read failed"
			return
		}
		io.WriteString(c, "upstream reply")
		result <- string(b)
	}()
	p, addr := newServer(t, 1, 5*time.Second, func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	})
	client, reader, status := connect(t, addr, "CONNECT", "api.anthropic.com:443", credential(), "")
	if status != 200 {
		t.Fatal(status)
	}
	io.WriteString(client, "client request")
	client.(*net.TCPConn).CloseWrite()
	b, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "upstream reply" {
		t.Fatalf("reply truncated: %q", b)
	}
	if got := <-result; got != "client request" {
		t.Fatalf("request changed: %s", got)
	}
	deadline := time.Now().Add(time.Second)
	for len(p.slots) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(p.slots) != 0 {
		t.Fatal("finished half-close retained slot")
	}
}

func TestPublicHTTPSDestinationPolicy(t *testing.T) {
	for _, tc := range []struct {
		dest string
		want bool
	}{{"example.org:443", true}, {"127.0.0.1:443", false}, {"bad..example:443", false}, {"example.org:80", false}, {"localhost:443", false}} {
		_, got := destinationPolicy(tc.dest, "public-https")
		if got != tc.want {
			t.Errorf("%s: got %v", tc.dest, got)
		}
	}
	if _, ok := destinationPolicy("example.org:443", ""); ok {
		t.Fatal("default policy broadened")
	}
}
