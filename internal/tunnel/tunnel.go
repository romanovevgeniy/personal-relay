// Package tunnel implements a bounded, authenticated CONNECT relay without TLS interception.
package tunnel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Options struct {
	Token         string
	Policy        string
	MaxConcurrent int
	Lifetime      time.Duration
}
type Proxy struct {
	opts        Options
	slots       chan struct{}
	dial        func(context.Context, string) (net.Conn, error)
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	connections map[net.Conn]struct{}
	closed      bool
}

func New(o Options) (*Proxy, error) {
	if o.Policy != "" && o.Policy != "allowlist" && o.Policy != "public-https" {
		return nil, errors.New("invalid tunnel policy")
	}
	return newProxy(o, func(ctx context.Context, dest string) (net.Conn, error) { return dialPublicPolicy(ctx, dest, o.Policy) })
}
func newProxy(o Options, dial func(context.Context, string) (net.Conn, error)) (*Proxy, error) {
	if o.Token == "" || o.MaxConcurrent <= 0 || o.Lifetime <= 0 {
		return nil, errors.New("invalid tunnel options")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Proxy{opts: o, slots: make(chan struct{}, o.MaxConcurrent), dial: dial, ctx: ctx, cancel: cancel, connections: make(map[net.Conn]struct{})}, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" && r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
		return
	}
	if !p.auth(r) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="personal-relay"`)
		http.Error(w, "proxy authentication required", 407)
		return
	}
	if r.Method != "CONNECT" {
		w.Header().Set("Allow", "CONNECT")
		http.Error(w, "CONNECT required", 405)
		return
	}
	dest, ok := destinationPolicy(r.Host, p.opts.Policy)
	if !ok || r.URL.Host != r.Host {
		http.Error(w, "destination not allowed", 403)
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many tunnels", 503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), p.opts.Lifetime)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
	up, err := p.dial(dialCtx, dest)
	cancelDial()
	if err != nil {
		http.Error(w, "destination unavailable", 502)
		return
	}
	defer up.Close()
	hijack, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "HTTP/1.1 required", 505)
		return
	}
	c, buffer, err := hijack.Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.connections[c] = struct{}{}
	p.connections[up] = struct{}{}
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.connections, c); delete(p.connections, up); p.mu.Unlock() }()
	// After hijacking, net/http's reader can cancel the request context on
	// a normal client half-close. The tunnel now owns its connections; only
	// its lifetime and Proxy.Close should cancel the remaining reply.
	deadline, _ := ctx.Deadline()
	tunnelCtx, cancelTunnel := context.WithDeadline(p.ctx, deadline)
	defer cancelTunnel()
	c.SetDeadline(deadline)
	up.SetDeadline(deadline)
	stopConn := context.AfterFunc(tunnelCtx, func() { c.Close(); up.Close() })
	defer stopConn()
	if _, err = buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err = buffer.Flush(); err != nil {
		return
	}
	done := make(chan error, 2)
	copyDirection := func(dst net.Conn, src io.Reader) {
		_, err := io.Copy(dst, src)
		if err == nil {
			err = closeWrite(dst)
		}
		done <- err
	}
	go copyDirection(up, buffer)
	go copyDirection(c, up)
	for range 2 {
		if err := <-done; err != nil {
			// A reset or copy failure is not a graceful half-close: unblock
			// the other copier and wait for both before releasing the slot.
			c.Close()
			up.Close()
		}
	}
}

func closeWrite(c net.Conn) error {
	if half, ok := c.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Close()
}

func (p *Proxy) Close() {
	p.cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for c := range p.connections {
		c.Close()
	}
}

func (p *Proxy) auth(r *http.Request) bool {
	values := r.Header.Values("Proxy-Authorization")
	if len(values) != 1 {
		return false
	}
	scheme, data, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return false
	}
	user, password, ok := strings.Cut(string(raw), ":")
	if !ok || user != "relay" {
		return false
	}
	a, b := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(p.opts.Token))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func destination(raw string) (string, bool) {
	host, port, err := net.SplitHostPort(raw)
	if err != nil || port != "443" {
		return "", false
	}
	host = strings.ToLower(host)
	switch host {
	case "api.anthropic.com", "claude.ai", "claude.com", "platform.claude.com":
		return net.JoinHostPort(host, "443"), true
	}
	return "", false
}

// destinationPolicy accepts only DNS names, never literal IP addresses.
func destinationPolicy(raw, policy string) (string, bool) {
	if policy != "public-https" {
		return destination(raw)
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil || port != "443" || len(host) > 253 || net.ParseIP(host) != nil {
		return "", false
	}
	host = strings.ToLower(host)
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", false
			}
		}
	}
	return net.JoinHostPort(host, port), true
}
