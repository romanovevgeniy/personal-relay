// Package controller coordinates SSH and the networkless persistent worker.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"personal-relay/internal/desktop/bridge"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/remote"
	workerruntime "personal-relay/internal/desktop/runtime"
)

type Status struct {
	State       string `json:"state"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Changed     bool   `json:"changed,omitempty"`
}
type Event struct {
	Phase string `json:"phase"`
}
type remoteClient interface {
	Done() <-chan struct{}
	Provision(context.Context, remote.Deployment, []byte, func(string)) (remote.Info, error)
	Verify(context.Context, remote.Info) error
	DialRequest(context.Context, remote.Info, remote.Deployment, bridge.Request) (net.Conn, error)
	RecoverTokens(context.Context, string) (string, string, string, error)
	Close() error
}
type Controller struct {
	op          sync.Mutex
	mu          sync.Mutex
	manager     *workerruntime.Manager
	bundle      []byte
	client      remoteClient
	session     *bridge.Session
	store       *profile.Store
	profileID   string
	memoryOnly  bool
	credentials remote.Credentials
	deployment  remote.Deployment
	info        remote.Info
	pending     *remote.HostKeyError
	state       string
	sessionID   string
	onProgress  func(Event)
}

func New(m *workerruntime.Manager, bundle []byte) *Controller {
	return &Controller{manager: m, bundle: append([]byte(nil), bundle...), state: "disconnected"}
}
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Status{State: c.state}
	if c.pending != nil {
		s.Fingerprint = c.pending.Fingerprint
		s.Changed = c.pending.Changed
	}
	return s
}
func (c *Controller) SetProgress(fn func(Event)) { c.mu.Lock(); c.onProgress = fn; c.mu.Unlock() }
func (c *Controller) event(phase string) {
	c.mu.Lock()
	fn := c.onProgress
	c.mu.Unlock()
	if fn != nil {
		fn(Event{Phase: phase})
	}
}

func (c *Controller) ConfigureSession(id string) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != "disconnected" {
		return errors.New("disconnect before changing session")
	}
	if !workerruntime.ValidSessionID(id) {
		return errors.New("invalid session ID")
	}
	c.sessionID = id
	return nil
}
func (c *Controller) begin() error {
	if !c.op.TryLock() {
		return errors.New("another operation is in progress")
	}
	return nil
}
func (c *Controller) Connect(ctx context.Context, credentials remote.Credentials, deployment remote.Deployment) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.mu.Lock()
	store, id := c.store, c.profileID
	c.mu.Unlock()
	if store != nil {
		p, e := store.Load(id)
		if e != nil {
			return e
		}
		if credentials.Host != p.Host || credentials.User != p.User || credentials.Port != p.Port || deployment.ID != p.ID || deployment.Mode != p.Mode {
			return errors.New("saved profile settings mismatch")
		}
		credentials.Fingerprint = p.Fingerprint
	}
	c.close()
	c.mu.Lock()
	c.credentials = credentials
	c.deployment = deployment
	c.mu.Unlock()
	return c.connect(ctx)
}
func (c *Controller) connect(ctx context.Context) error {
	c.event("connecting")
	c.mu.Lock()
	credentials := c.credentials
	c.mu.Unlock()
	client, e := remote.Dial(ctx, credentials)
	if e != nil {
		var h *remote.HostKeyError
		c.mu.Lock()
		if errors.As(e, &h) {
			c.pending = h
			c.state = "trust-required"
		} else {
			c.state = "disconnected"
		}
		c.mu.Unlock()
		return e
	}
	c.mu.Lock()
	c.client = client
	c.pending = nil
	c.state = "connected"
	c.mu.Unlock()
	go c.watchRemote(client)
	return nil
}
func (c *Controller) Trust(ctx context.Context, fingerprint string) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.mu.Lock()
	if c.pending == nil || fingerprint != c.pending.Fingerprint {
		c.mu.Unlock()
		return errors.New("host fingerprint mismatch")
	}
	c.credentials.Fingerprint = fingerprint
	c.pending = nil
	c.mu.Unlock()
	return c.connect(ctx)
}
func (c *Controller) Install(ctx context.Context) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.mu.Lock()
	client, d, state := c.client, c.deployment, c.state
	c.mu.Unlock()
	if state != "connected" {
		return errors.New("connection must be idle before installation")
	}
	if client == nil || c.manager == nil || len(c.bundle) == 0 {
		return errors.New("connection or installation bundle unavailable")
	}
	c.event("installing")
	info, e := client.Provision(ctx, d, c.bundle, func(string) {})
	if e == nil {
		e = client.Verify(ctx, info)
	}
	if e != nil {
		c.close()
		return errors.New("remote installation or verification failed")
	}
	if e = c.manager.Create(ctx); e != nil {
		c.close()
		return e
	}
	c.mu.Lock()
	c.info = info
	c.mu.Unlock()
	return c.attach(ctx, client, info, d)
}
func (c *Controller) attach(ctx context.Context, client remoteClient, info remote.Info, d remote.Deployment) error {
	c.event("attaching")
	rw, e := c.manager.Attach(ctx)
	if e != nil {
		c.close()
		return e
	}
	return c.attachStream(ctx, client, info, d, rw)
}
func (c *Controller) attachStream(ctx context.Context, client remoteClient, info remote.Info, d remote.Deployment, rw io.ReadWriteCloser) error {
	s, e := bridge.New(rw, true, func(ctx context.Context, r bridge.Request) (net.Conn, error) {
		conn, err := client.DialRequest(ctx, info, d, r)
		// Channel-open cancellation may close the whole SSH client; ordinary
		// destination rejection leaves unrelated streams untouched.
		if err != nil && ctx.Err() != nil {
			go c.invalidate(client)
		}
		return conn, err
	})
	if e != nil {
		rw.Close()
		c.close()
		return errors.New("bridge unavailable")
	}
	readiness, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		attempt, done := context.WithTimeout(readiness, time.Second)
		conn, err := s.Open(attempt, bridge.Request{Kind: "local", Target: "browser"})
		done()
		if err == nil {
			conn.Close()
			break
		}
		select {
		case <-readiness.Done():
			s.Close()
			c.close()
			return errors.New("worker bridge or browser unavailable")
		case <-s.Done():
			s.Close()
			c.close()
			return errors.New("worker bridge unavailable")
		case <-time.After(100 * time.Millisecond):
		}
	}
	c.mu.Lock()
	if c.client != client {
		c.mu.Unlock()
		s.Close()
		return errors.New("SSH transport unavailable")
	}
	select {
	case <-client.Done():
		c.mu.Unlock()
		s.Close()
		c.invalidate(client)
		return errors.New("SSH transport unavailable")
	default:
	}
	c.session = s
	c.state = "ready"
	c.mu.Unlock()
	go func() { <-s.Done(); c.invalidate(client) }()
	go c.watchRemote(client)
	return nil
}
func (c *Controller) watchRemote(client remoteClient) { <-client.Done(); c.invalidate(client) }
func (c *Controller) invalidate(client remoteClient) {
	c.mu.Lock()
	if c.client != client {
		c.mu.Unlock()
		return
	}
	s := c.session
	c.session = nil
	c.client = nil
	c.state = "disconnected"
	c.mu.Unlock()
	if s != nil {
		s.Close()
	}
	client.Close()
}
func (c *Controller) close() {
	c.mu.Lock()
	s, client := c.session, c.client
	c.session = nil
	c.client = nil
	c.pending = nil
	c.state = "disconnected"
	c.mu.Unlock()
	if s != nil {
		s.Close()
	}
	if client != nil {
		client.Close()
	}
}
func (c *Controller) Disconnect(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.close()
	return nil
}
func (c *Controller) Reconnect(ctx context.Context) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.close()
	if e := c.connect(ctx); e != nil {
		return e
	}
	c.mu.Lock()
	client, info, d := c.client, c.info, c.deployment
	c.mu.Unlock()
	if info.Version == "" {
		c.close()
		return errors.New("installation information unavailable")
	}
	if e := client.Verify(ctx, info); e != nil {
		c.close()
		return errors.New("remote verification failed")
	}
	if c.manager == nil {
		c.close()
		return errors.New("worker unavailable")
	}
	if e := c.manager.Create(ctx); e != nil {
		c.close()
		return e
	}
	return c.attach(ctx, client, info, d)
}
func (c *Controller) Launch(ctx context.Context, action string, tty bool, in io.Reader, out, errout io.Writer) error {
	c.mu.Lock()
	mode := c.deployment.Mode
	c.mu.Unlock()
	if mode == "both" {
		mode = "subscription"
	}
	return c.LaunchMode(ctx, action, mode, tty, in, out, errout)
}

// LaunchMode accepts an explicit api/subscription choice within the profile's mode.
func (c *Controller) LaunchMode(ctx context.Context, action, choice string, tty bool, in io.Reader, out, errout io.Writer) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.mu.Lock()
	ready := c.session != nil
	id, mode := c.sessionID, c.deployment.Mode
	c.mu.Unlock()
	if !ready || c.manager == nil {
		return errors.New("reconnect before launch")
	}
	if !workerruntime.AllowedLaunchMode(mode, choice) {
		return errors.New("launch mode unavailable")
	}
	return c.manager.Launch(ctx, id, action, choice, tty, in, out, errout)
}

// Browser opens one bidirectional connection to the worker's loopback noVNC server.
// The embedding UI must proxy HTTP and WebSocket traffic over separate calls.
func (c *Controller) Browser(ctx context.Context) (net.Conn, error) {
	c.mu.Lock()
	s := c.session
	c.mu.Unlock()
	if s == nil {
		return nil, errors.New("reconnect before opening browser")
	}
	return s.Open(ctx, bridge.Request{Kind: "local", Target: "browser"})
}

// SecretBundle must only be stored using the profile vault, never settings JSON.
type SecretBundle struct {
	Credentials remote.Credentials
	Deployment  remote.Deployment
	Info        remote.Info
}

func NewStored(m *workerruntime.Manager, bundle []byte, store *profile.Store, id string, memoryOnly bool) (*Controller, error) {
	if m == nil || store == nil {
		return nil, errors.New("profile store or worker unavailable")
	}
	p, e := store.Load(id)
	if e != nil {
		return nil, e
	}
	if p.ID != m.Config.ID || p.Project != m.Config.Project || p.Image != m.Config.Image || !workerruntime.ValidSessionID(p.SessionID) {
		return nil, errors.New("profile worker mismatch")
	}
	raw, e := store.Secret(id, memoryOnly)
	if e != nil {
		return nil, e
	}
	var secrets SecretBundle
	if json.Unmarshal([]byte(raw), &secrets) != nil {
		return nil, errors.New("invalid stored credentials")
	}
	if secrets.Deployment.ID != p.ID || secrets.Deployment.Mode != p.Mode || secrets.Credentials.Host != p.Host || secrets.Credentials.User != p.User || secrets.Credentials.Port != p.Port || secrets.Credentials.Fingerprint != p.Fingerprint || secrets.Info.APIPort != p.APIPort || secrets.Info.TunnelPort != p.TunnelPort {
		return nil, errors.New("stored profile mismatch")
	}

	c := New(m, bundle)
	c.store = store
	c.profileID = id
	c.memoryOnly = memoryOnly
	c.sessionID = p.SessionID
	c.credentials = secrets.Credentials
	c.deployment = secrets.Deployment
	c.info = secrets.Info
	return c, nil
}
func (c *Controller) SaveProfile(store *profile.Store, memoryOnly bool) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	if store == nil || c.manager == nil {
		return errors.New("profile store or worker unavailable")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !workerruntime.ValidSessionID(c.sessionID) {
		return errors.New("invalid session ID")
	}
	b, e := json.Marshal(SecretBundle{c.credentials, c.deployment, c.info})
	if e != nil {
		return e
	}
	cfg := c.manager.Config
	p := profile.Settings{ID: cfg.ID, Project: cfg.Project, Image: cfg.Image, SessionID: c.sessionID, Host: c.credentials.Host, User: c.credentials.User, Port: c.credentials.Port, Fingerprint: c.credentials.Fingerprint, Mode: c.deployment.Mode, APIPort: c.info.APIPort, TunnelPort: c.info.TunnelPort}
	if e = store.PutSecret(cfg.ID, string(b), memoryOnly); e != nil {
		return e
	}
	if e = store.Save(p); e != nil {
		return e
	}
	c.store = store
	c.profileID = cfg.ID
	c.memoryOnly = memoryOnly
	return nil
}

// NewRestored loads non-secret settings. Call Connect (and Trust if requested),
// then Recover to obtain the existing relay tokens without provisioning again.
func NewRestored(m *workerruntime.Manager, bundle []byte, store *profile.Store, id string) (*Controller, error) {
	if m == nil || store == nil {
		return nil, errors.New("profile store or worker unavailable")
	}
	p, e := store.Load(id)
	if e != nil {
		return nil, e
	}
	if p.ID != m.Config.ID || p.Project != m.Config.Project || p.Image != m.Config.Image || !workerruntime.ValidSessionID(p.SessionID) {
		return nil, errors.New("profile worker mismatch")
	}
	c := New(m, bundle)
	c.store = store
	c.profileID = id
	c.memoryOnly = true
	c.sessionID = p.SessionID
	c.credentials = remote.Credentials{Host: p.Host, User: p.User, Port: p.Port, Fingerprint: p.Fingerprint}
	c.deployment = remote.Deployment{ID: id, Mode: p.Mode, APIPort: p.APIPort, TunnelPort: p.TunnelPort}
	c.info = remote.Info{APIPort: p.APIPort, TunnelPort: p.TunnelPort, Version: "1"}
	return c, nil
}

// Recover must follow an explicitly authenticated Connect/Trust. It never installs.
func (c *Controller) Recover(ctx context.Context) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	c.mu.Lock()
	client, d, info, state := c.client, c.deployment, c.info, c.state
	c.mu.Unlock()
	if state != "connected" {
		return errors.New("connection must be idle before recovery")
	}
	if client == nil || c.manager == nil {
		return errors.New("connection unavailable")
	}
	mode, tunnel, gateway, e := client.RecoverTokens(ctx, d.ID)
	if e != nil {
		c.close()
		return errors.New("deployment recovery failed")
	}
	if (d.Mode == "subscription" && mode != "subscription") || ((d.Mode == "api" || d.Mode == "both") && mode != "both") {
		c.close()
		return errors.New("deployment mode mismatch")
	}
	d.TunnelToken = tunnel
	d.GatewayToken = gateway
	if e = client.Verify(ctx, info); e != nil {
		c.close()
		return errors.New("remote verification failed")
	}
	if e = c.manager.Create(ctx); e != nil {
		c.close()
		return e
	}
	c.mu.Lock()
	c.deployment = d
	c.mu.Unlock()
	return c.attach(ctx, client, info, d)
}

// PrepareSession persists a new session ID before a terminal helper starts it.
// The worker's flock is authoritative for duplicate concurrent launches.
func (c *Controller) PrepareSession(id string) error {
	if e := c.begin(); e != nil {
		return e
	}
	defer c.op.Unlock()
	if !workerruntime.ValidSessionID(id) {
		return errors.New("invalid session ID")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != "ready" || c.store == nil {
		return errors.New("ready saved profile required")
	}
	p, e := c.store.Load(c.profileID)
	if e != nil {
		return e
	}
	p.SessionID = id
	if e = c.store.Save(p); e != nil {
		return e
	}
	c.sessionID = id
	return nil
}
