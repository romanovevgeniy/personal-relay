// Package remote provides a pinned SSH transport for desktop relay deployments.
package remote

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"personal-relay/internal/desktop/bridge"
)

type Credentials struct {
	Host, User, Password, PrivateKey, Passphrase, Fingerprint, SudoPassword string
	Port                                                                    int
}
type HostKeyError struct {
	Fingerprint string
	Changed     bool
}

func (e *HostKeyError) Error() string {
	if e.Changed {
		return "SSH host key changed"
	}
	return "SSH host key requires confirmation"
}

type Deployment struct {
	ID, Mode, APIKey, GatewayToken, TunnelToken string
	APIPort, TunnelPort                         int
}
type Info struct {
	APIPort, TunnelPort int
	Version             string
}
type Client struct {
	ssh          *ssh.Client
	sudoPassword string
	done         chan struct{}
}

func Dial(ctx context.Context, c Credentials) (*Client, error) {
	if c.Host == "" || c.User == "" || c.Port < 0 || c.Port > 65535 {
		return nil, errors.New("invalid SSH settings")
	}
	if c.Port == 0 {
		c.Port = 22
	}
	var auth []ssh.AuthMethod
	if c.Password != "" {
		auth = append(auth, ssh.Password(c.Password))
	}
	if c.PrivateKey != "" {
		var signer ssh.Signer
		var err error
		if c.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(c.PrivateKey), []byte(c.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(c.PrivateKey))
		}
		if err != nil {
			return nil, errors.New("invalid SSH private key")
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	cfg := &ssh.ClientConfig{User: c.User, Auth: auth, HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(k)
		if c.Fingerprint != fp {
			return &HostKeyError{Fingerprint: fp, Changed: c.Fingerprint != ""}
		}
		return nil
	}}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
	if err != nil {
		return nil, errors.New("SSH connection unavailable")
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	conn, chans, reqs, err := ssh.NewClientConn(raw, net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), cfg)
	if err != nil {
		raw.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var hk *HostKeyError
		if errors.As(err, &hk) {
			return nil, hk
		}
		return nil, errors.New("SSH authentication or connection failed")
	}
	if ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
	}
	client := &Client{ssh: ssh.NewClient(conn, chans, reqs), sudoPassword: c.SudoPassword, done: make(chan struct{})}
	go func() { _ = client.ssh.Wait(); close(client.done) }()
	return client, nil
}

// Done closes when the underlying SSH transport ends, including a canceled channel open.
func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Close() error {
	if c.ssh == nil {
		return nil
	}
	return c.ssh.Close()
}
func validDeployment(d Deployment) bool {
	if len(d.ID) == 0 || len(d.ID) > 48 || (d.Mode != "api" && d.Mode != "both" && d.Mode != "subscription") {
		return false
	}
	for _, r := range d.ID {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	if d.ID[0] == '-' || d.ID[len(d.ID)-1] == '-' {
		return false
	}
	for _, p := range []int{d.APIPort, d.TunnelPort} {
		if p < 0 || p > 65535 {
			return false
		}
	}
	return true
}
func (c *Client) newSession(ctx context.Context) (*ssh.Session, error) {
	if c.ssh == nil {
		return nil, errors.New("SSH unavailable")
	}
	type result struct {
		session *ssh.Session
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		session, err := c.ssh.NewSession()
		ch <- result{session, err}
	}()
	select {
	case <-ctx.Done():
		// SSH has no per-channel open cancellation. Closing the transport unblocks
		// the pending open; callers must reconnect after a canceled open.
		_ = c.ssh.Close()
		r := <-ch
		if r.session != nil {
			_ = r.session.Close()
		}
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, errors.New("SSH session unavailable")
		}
		return r.session, nil
	}
}
func (c *Client) dialContext(ctx context.Context, addr string) (net.Conn, error) {
	if c.ssh == nil {
		return nil, errors.New("SSH unavailable")
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := c.ssh.Dial("tcp", addr)
		ch <- result{conn, err}
	}()
	select {
	case <-ctx.Done():
		_ = c.ssh.Close()
		r := <-ch
		if r.conn != nil {
			_ = r.conn.Close()
		}
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, errors.New("remote service unavailable")
		}
		return &deadlineConn{Conn: r.conn}, nil
	}
}
func (c *Client) Verify(ctx context.Context, info Info) error {
	for _, p := range []int{info.APIPort, info.TunnelPort} {
		if p == 0 {
			continue
		}
		conn, err := c.dialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		_, err = io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
		if err == nil {
			var resp *http.Response
			resp, err = http.ReadResponse(bufio.NewReader(conn), nil)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode != 200 {
					err = errors.New("unhealthy")
				}
			}
		}
		stop()
		conn.Close()
		if err != nil {
			return errors.New("remote health check failed")
		}
	}
	return nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *Client) DialRequest(ctx context.Context, info Info, d Deployment, req bridge.Request) (net.Conn, error) {
	if !validDeployment(d) {
		return nil, errors.New("invalid deployment")
	}
	switch req.Kind {
	case "connect":
		if req.Target == "" || strings.ContainsAny(req.Target, "\r\n ") || info.TunnelPort < 1 || info.TunnelPort > 65535 {
			return nil, errors.New("invalid request")
		}
		conn, err := c.dialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(info.TunnelPort)))
		if err != nil {
			return nil, err
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		credential := base64.StdEncoding.EncodeToString([]byte("relay:" + d.TunnelToken))
		_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", req.Target, req.Target, credential)
		r := bufio.NewReader(conn)
		if err == nil {
			var resp *http.Response
			resp, err = http.ReadResponse(r, &http.Request{Method: "CONNECT"})
			if err == nil && resp.StatusCode != 200 {
				err = errors.New("CONNECT rejected")
			}
		}
		if err != nil {
			conn.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("remote CONNECT failed")
		}
		return &bufferedConn{conn, r}, nil
	case "api":
		if req.Target != "" || info.APIPort < 1 || info.APIPort > 65535 {
			return nil, errors.New("invalid request")
		}
		conn, err := c.dialContext(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(info.APIPort)))
		if err != nil {
			return nil, err
		}
		local, peer := net.Pipe()
		go proxyAPI(peer, conn, d.GatewayToken)
		return &linkedConn{Conn: local, up: conn}, nil
	default:
		return nil, errors.New("unsupported request")
	}
}

// linkedConn ties the caller's pipe to the SSH channel even while the
// request body is still blocked writing to an unresponsive server.
type linkedConn struct {
	net.Conn
	up net.Conn
}

func (c *linkedConn) Close() error { err := c.Conn.Close(); _ = c.up.Close(); return err }
func proxyAPI(local, up net.Conn, token string) {
	defer local.Close()
	defer up.Close()
	r, err := http.ReadRequest(bufio.NewReader(local))
	if err != nil {
		return
	}
	defer r.Body.Close()
	r.Header.Del("Authorization")
	r.Header.Del("X-Api-Key")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Close = true
	done := make(chan struct{})
	go func() { io.Copy(local, up); close(done) }()
	if err := r.Write(up); err != nil {
		return
	}
	// The request is complete and the upstream may never send a response. Watch
	// the other side of the pipe so closing the caller also closes the SSH channel.
	go func() { var b [1]byte; _, _ = local.Read(b[:]); _ = up.Close() }()
	<-done
}

// SSH channels do not support net.Conn deadlines. Close on expiration so that
// reads and writes unblock instead of waiting indefinitely.
type deadlineConn struct {
	net.Conn
	mu                              sync.Mutex
	readTimer, writeTimer           *time.Timer
	readGeneration, writeGeneration uint64
	expired                         bool
}

func (c *deadlineConn) set(t time.Time, read, write bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	set := func(timer **time.Timer, generation *uint64) {
		*generation++
		current := *generation
		if *timer != nil {
			(*timer).Stop()
			*timer = nil
		}
		if !t.IsZero() {
			*timer = time.AfterFunc(time.Until(t), func() { c.expire(generation, current) })
		}
	}
	if read {
		set(&c.readTimer, &c.readGeneration)
	}
	if write {
		set(&c.writeTimer, &c.writeGeneration)
	}
	return nil
}
func (c *deadlineConn) expire(generation *uint64, current uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if *generation != current {
		return
	}
	c.expired = true
	_ = c.Conn.Close()
}
func (c *deadlineConn) SetDeadline(t time.Time) error      { return c.set(t, true, true) }
func (c *deadlineConn) SetReadDeadline(t time.Time) error  { return c.set(t, true, false) }
func (c *deadlineConn) SetWriteDeadline(t time.Time) error { return c.set(t, false, true) }
func (c *deadlineConn) Read(p []byte) (int, error) {
	n, e := c.Conn.Read(p)
	if e != nil {
		c.mu.Lock()
		expired := c.expired
		c.mu.Unlock()
		if expired {
			return n, os.ErrDeadlineExceeded
		}
	}
	return n, e
}
func (c *deadlineConn) Write(p []byte) (int, error) {
	n, e := c.Conn.Write(p)
	if e != nil {
		c.mu.Lock()
		expired := c.expired
		c.mu.Unlock()
		if expired {
			return n, os.ErrDeadlineExceeded
		}
	}
	return n, e
}
func (c *deadlineConn) Close() error {
	c.mu.Lock()
	c.readGeneration++
	c.writeGeneration++
	if c.readTimer != nil {
		c.readTimer.Stop()
	}
	if c.writeTimer != nil {
		c.writeTimer.Stop()
	}
	c.mu.Unlock()
	return c.Conn.Close()
}
