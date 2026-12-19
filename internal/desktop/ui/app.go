package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"personal-relay/internal/desktop/controller"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/remote"
	workerruntime "personal-relay/internal/desktop/runtime"
)

const workerImage = "personal-relay-worker:desktop-v1"

type App struct {
	checkDocker                            func(context.Context) (string, error)
	mu                                     sync.Mutex
	store                                  *profile.Store
	ProfilesRoot                           string
	bundle                                 []byte
	ctrl                                   *controller.Controller
	manager                                *workerruntime.Manager
	id, mode                               string
	restored, needsCredentials, memoryOnly bool
	closing                                bool
	op                                     operation
	quit                                   func()
}

func NewApp(store *profile.Store, bundle []byte, quit func()) *App {
	return &App{store: store, bundle: append([]byte(nil), bundle...), quit: quit}
}

type connectInput struct {
	TargetID     *string `json:"targetID,omitempty"`
	Host         string  `json:"host"`
	User         string  `json:"user"`
	Port         int     `json:"port"`
	Password     string  `json:"password"`
	PrivateKey   string  `json:"privateKey"`
	Passphrase   string  `json:"passphrase"`
	SudoPassword string  `json:"sudoPassword"`
	Project      string  `json:"project"`
	Mode         string  `json:"mode"`
	APIKey       string  `json:"apiKey"`
	MemoryOnly   *bool   `json:"memoryOnly"`
}

func (v connectInput) memoryOnly() bool { return v.MemoryOnly == nil || *v.MemoryOnly }

type idInput struct {
	ID string `json:"id"`
}
type trustInput struct {
	ID          string `json:"id,omitempty"`
	Fingerprint string `json:"fingerprint"`
}
type saveInput struct {
	MemoryOnly bool `json:"memoryOnly"`
}
type launchInput struct {
	ID     string `json:"id,omitempty"`
	Action string `json:"action"`
	Mode   string `json:"mode"`
}

// PublicStatus is shared by the browser wizard and the console client.
type PublicStatus struct {
	ServerVersion    string         `json:"serverVersion,omitempty"`
	BundleVersion    string         `json:"bundleVersion,omitempty"`
	CanUpdate        bool           `json:"canUpdate"`
	State            string         `json:"state"`
	Fingerprint      string         `json:"fingerprint,omitempty"`
	Changed          bool           `json:"changed,omitempty"`
	ID               string         `json:"id,omitempty"`
	Mode             string         `json:"mode,omitempty"`
	NeedsCredentials bool           `json:"needsCredentials"`
	AssetsReady      bool           `json:"assetsReady"`
	Operation        operationState `json:"operation"`
}

func (a *App) status() PublicStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := PublicStatus{State: "disconnected", ID: a.id, Mode: a.mode, NeedsCredentials: a.needsCredentials, Operation: a.op.snapshot(), AssetsReady: len(a.bundle) > 0}
	if a.ctrl != nil {
		c := a.ctrl.Status()
		s.State = c.State
		s.ServerVersion = c.ServerVersion
		if s.AssetsReady {
			s.BundleVersion = remote.ServerVersion
		}
		s.CanUpdate = c.CanUpdate
		s.Fingerprint = c.Fingerprint
		s.Changed = c.Changed
	}
	return s
}
func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func bad(w http.ResponseWriter) {
	http.Error(w, "Некорректные данные.", http.StatusBadRequest)
}
func (a *App) begin(w http.ResponseWriter, phase string, fn func(context.Context) error) {
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		http.Error(w, "Приложение завершается.", http.StatusConflict)
		return
	}
	err := a.op.start(phase, fn)
	a.mu.Unlock()
	if err != nil {
		http.Error(w, "Операция уже выполняется.", http.StatusConflict)
		return
	}
	jsonResponse(w, http.StatusAccepted, map[string]bool{"accepted": true})
}
func (a *App) current(c *controller.Controller) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ctrl == c
}

type recoveryController interface {
	Recover(context.Context) error
	SaveProfile(*profile.Store, bool) error
}

func recoverConnected(ctx context.Context, c recoveryController, store *profile.Store, memoryOnly bool, progress func(string)) error {
	if progress != nil {
		progress("recovering")
	}
	if err := c.Recover(ctx); err != nil {
		return err
	}
	if progress != nil {
		progress("saving")
	}
	return c.SaveProfile(store, memoryOnly)
}

type profileSaver interface {
	SaveProfile(*profile.Store, bool) error
}

func (a *App) savePolicy(c profileSaver, memoryOnly bool) error {
	if err := c.SaveProfile(a.store, memoryOnly); err != nil {
		return err
	}
	a.mu.Lock()
	a.memoryOnly = memoryOnly
	a.mu.Unlock()
	return nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return hex.EncodeToString(b), nil
}
func validConnect(v connectInput) bool {
	return v.Host != "" && len(v.Host) <= 255 && v.User != "" && len(v.User) <= 128 && v.Port > 0 && v.Port <= 65535 && len(v.PrivateKey) <= 64<<10 && len(v.Password) <= 4096 && len(v.Passphrase) <= 4096 && len(v.SudoPassword) <= 4096 && len(v.APIKey) <= 4096 && (v.Password != "" || v.PrivateKey != "")
}
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/api/profiles" {
		jsonResponse(w, 200, ListProfiles(a.ProfilesRoot, a.store))
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/status" {
		jsonResponse(w, 200, a.status())
		return
	}
	if r.Method == http.MethodGet && (r.URL.Path == "/browser" || strings.HasPrefix(r.URL.Path, "/browser/")) {
		a.mu.Lock()
		c := a.ctrl
		a.mu.Unlock()
		if c == nil {
			http.Error(w, "Браузер недоступен.", http.StatusServiceUnavailable)
			return
		}
		BrowserProxy(c.Browser).ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	checkDocker := a.checkDocker
	if checkDocker == nil {
		checkDocker = CheckDocker
	}
	switch r.URL.Path {
	case "/api/check":
		a.begin(w, "checking", func(ctx context.Context) error { _, e := checkDocker(ctx); return e })
	case "/api/pick-project":
		p, e := ChooseProject()
		if e != nil {
			http.Error(w, "Не удалось открыть выбор папки. Введите путь вручную.", http.StatusServiceUnavailable)
			return
		}
		jsonResponse(w, 200, map[string]string{"project": p})
	case "/api/connect":
		var v connectInput
		if DecodeJSON(w, r, &v, 96<<10) != nil {
			bad(w)
			return
		}
		a.mu.Lock()
		restored := a.restored
		c := a.ctrl
		id := a.id
		mode := a.mode
		a.mu.Unlock()
		// An explicit empty target starts a fresh deployment. A saved ID binds
		// credentials to the profile selected before the CLI prompt.
		if v.TargetID != nil {
			if *v.TargetID == "" {
				restored = false
			} else if !restored || *v.TargetID != id {
				bad(w)
				return
			}
		}
		if restored {
			if (v.Password == "" && v.PrivateKey == "") || len(v.Password) > 4096 || len(v.PrivateKey) > 64<<10 || len(v.Passphrase) > 4096 || len(v.SudoPassword) > 4096 {
				bad(w)
				return
			}
			if c == nil {
				bad(w)
				return
			}
			a.begin(w, "connecting", func(ctx context.Context) error {
				if !a.current(c) {
					return errors.New("profile changed")
				}
				if _, e := checkDocker(ctx); e != nil {
					return e
				}
				p, e := a.store.Load(id)
				if e != nil {
					return e
				}
				creds := remote.Credentials{Host: p.Host, User: p.User, Port: p.Port, Password: v.Password, PrivateKey: v.PrivateKey, Passphrase: v.Passphrase, SudoPassword: v.SudoPassword}
				e = c.Connect(ctx, creds, remote.Deployment{ID: id, Mode: mode, APIPort: p.APIPort, TunnelPort: p.TunnelPort})
				if e != nil {
					return e
				}
				a.mu.Lock()
				a.needsCredentials = false
				memory := a.memoryOnly
				a.mu.Unlock()
				return recoverConnected(ctx, c, a.store, memory, a.op.progress)
			})
			return
		}
		if !validConnect(v) || (c != nil && c.Status().State != "disconnected") || v.Project == "" || (v.Mode != "api" && v.Mode != "subscription" && v.Mode != "both") || (v.Mode != "subscription" && v.APIKey == "") {
			bad(w)
			return
		}
		a.begin(w, "connecting", func(ctx context.Context) error {
			if !a.current(c) || (c != nil && c.Status().State != "disconnected") {
				return errors.New("profile changed")
			}
			if _, e := checkDocker(ctx); e != nil {
				return e
			}
			if len(a.bundle) == 0 {
				return errors.New("bundle unavailable")
			}
			random, e := randomHex(8)
			if e != nil {
				return e
			}
			id := "p-" + random
			m, e := workerruntime.New(workerruntime.Config{ID: id, Project: v.Project, Image: workerImage})
			if e != nil {
				return e
			}
			session, e := profile.NewSessionID()
			if e != nil {
				return e
			}
			c := controller.New(m, a.bundle)
			c.SetProgress(func(e controller.Event) { a.op.progress(e.Phase) })
			if e = c.ConfigureSession(session); e != nil {
				return e
			}
			gateway, e := randomHex(32)
			if e != nil {
				return e
			}
			tunnel, e := randomHex(32)
			if e != nil {
				return e
			}
			a.mu.Lock()
			a.ctrl = c
			a.manager = m
			a.id = id
			a.mode = v.Mode
			a.restored = false
			a.memoryOnly = v.memoryOnly()
			a.mu.Unlock()
			return c.Connect(ctx, remote.Credentials{Host: v.Host, User: v.User, Port: v.Port, Password: v.Password, PrivateKey: v.PrivateKey, Passphrase: v.Passphrase, SudoPassword: v.SudoPassword}, remote.Deployment{ID: id, Mode: v.Mode, APIKey: v.APIKey, GatewayToken: gateway, TunnelToken: tunnel, APIPort: 28080, TunnelPort: 28081})
		})
	case "/api/trust":
		var v trustInput
		if DecodeJSON(w, r, &v, 1024) != nil || v.Fingerprint == "" {
			bad(w)
			return
		}
		a.mu.Lock()
		c, id := a.ctrl, a.id
		a.mu.Unlock()
		if c == nil || (v.ID != "" && v.ID != id) {
			bad(w)
			return
		}
		a.begin(w, "connecting", func(ctx context.Context) error {
			if !a.current(c) {
				return errors.New("profile changed")
			}
			if _, e := checkDocker(ctx); e != nil {
				return e
			}
			if err := c.Trust(ctx, v.Fingerprint); err != nil {
				return err
			}
			a.mu.Lock()
			a.needsCredentials = false
			restored, memory := a.restored, a.memoryOnly
			a.mu.Unlock()
			if restored {
				return recoverConnected(ctx, c, a.store, memory, a.op.progress)
			}
			return nil
		})
	case "/api/server-logs":
		var v idInput
		if DecodeJSON(w, r, &v, 1024) != nil || !profile.ValidID(v.ID) {
			bad(w)
			return
		}
		a.mu.Lock()
		c := a.ctrl
		a.mu.Unlock()
		if c == nil {
			bad(w)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		lines, err := c.ServerLogs(ctx, v.ID)
		if err != nil {
			bad(w)
			return
		}
		jsonResponse(w, 200, lines)
	case "/api/update":
		var v struct {
			ID      string `json:"id"`
			Version string `json:"version"`
		}
		if DecodeJSON(w, r, &v, 1024) != nil || !profile.ValidID(v.ID) || !remote.CanUpdate(v.Version) {
			bad(w)
			return
		}
		a.mu.Lock()
		c, id := a.ctrl, a.id
		a.mu.Unlock()
		if c == nil || v.ID != id {
			bad(w)
			return
		}
		status := c.Status()
		if !status.CanUpdate || status.ServerVersion != v.Version {
			bad(w)
			return
		}
		a.begin(w, "updating", func(ctx context.Context) error {
			if !a.current(c) {
				return errors.New("profile changed")
			}
			return c.UpdateServer(ctx, id, v.Version)
		})
	case "/api/install":
		var target idInput
		if DecodeJSON(w, r, &target, 1024) != nil {
			bad(w)
			return
		}
		a.mu.Lock()
		c, m, restored, memory, id := a.ctrl, a.manager, a.restored, a.memoryOnly, a.id
		a.mu.Unlock()
		if (target.ID != "" && target.ID != id) || c == nil || m == nil || c.Status().State != "connected" {
			bad(w)
			return
		}
		a.begin(w, "installing", func(ctx context.Context) error {
			if !a.current(c) {
				return errors.New("profile changed")
			}
			if restored {
				if _, e := checkDocker(ctx); e != nil {
					return e
				}
				return recoverConnected(ctx, c, a.store, memory, a.op.progress)
			}
			a.op.progress("building")
			dir, e := WorkerContext(ctx)
			if e != nil {
				return e
			}
			defer os.RemoveAll(dir)
			if e = m.Build(ctx, dir); e != nil {
				return e
			}
			a.op.progress("saving")
			if e = c.ConfigureCheckpoint(a.store, memory); e != nil {
				return e
			}
			// Once the identity is durable, every retry follows this profile, including
			// a local worker failure after successful server provisioning.
			a.mu.Lock()
			a.restored = true
			a.mu.Unlock()
			if e = c.Install(ctx); e != nil {
				a.mu.Lock()
				a.needsCredentials = c.Status().State == "disconnected"
				a.mu.Unlock()
				return e
			}
			a.op.progress("saving")
			return c.SaveProfile(a.store, memory)
		})
	case "/api/save":
		var v saveInput
		if DecodeJSON(w, r, &v, 1024) != nil {
			bad(w)
			return
		}
		a.mu.Lock()
		c := a.ctrl
		a.mu.Unlock()
		if c == nil {
			bad(w)
			return
		}
		a.begin(w, "saving", func(ctx context.Context) error {
			if !a.current(c) {
				return errors.New("profile changed")
			}
			return a.savePolicy(c, v.MemoryOnly)
		})
	case "/api/reconnect":
		var v idInput
		if DecodeJSON(w, r, &v, 1024) != nil || !profile.ValidID(v.ID) {
			bad(w)
			return
		}
		a.begin(w, "reconnecting", func(ctx context.Context) error {
			if _, e := checkDocker(ctx); e != nil {
				return e
			}
			p, e := a.store.Load(v.ID)
			if e != nil {
				return e
			}
			m, e := workerruntime.New(workerruntime.Config{ID: p.ID, Project: p.Project, Image: p.Image})
			if e != nil {
				return e
			}
			c, needs, e := a.restoreProfile(ctx, p, m)
			if e != nil {
				return e
			}
			c.SetProgress(func(e controller.Event) { a.op.progress(e.Phase) })
			if needs {
				return nil
			}
			return c.Reconnect(ctx)
		})
	case "/api/disconnect":
		var v struct{}
		if DecodeJSON(w, r, &v, 1024) != nil {
			bad(w)
			return
		}
		a.mu.Lock()
		c := a.ctrl
		a.mu.Unlock()
		if c == nil {
			bad(w)
			return
		}
		a.begin(w, "disconnecting", func(ctx context.Context) error {
			if !a.current(c) {
				return errors.New("profile changed")
			}
			return c.Disconnect(ctx)
		})
	case "/api/launch", "/api/prepare-terminal":
		prepare := r.URL.Path == "/api/prepare-terminal"
		var v launchInput
		if DecodeJSON(w, r, &v, 1024) != nil || (v.Action != "new" && v.Action != "resume") {
			bad(w)
			return
		}
		a.mu.Lock()
		c, id, mode := a.ctrl, a.id, a.mode
		a.mu.Unlock()
		if (prepare && (v.ID != id || !profile.ValidID(id))) || c == nil || c.Status().State != "ready" || !workerruntime.AllowedLaunchMode(mode, v.Mode) {
			bad(w)
			return
		}
		a.begin(w, "launching", func(ctx context.Context) error {
			if !a.current(c) || c.Status().State != "ready" {
				return errors.New("profile changed")
			}
			if _, e := checkDocker(ctx); e != nil {
				return e
			}
			if v.Action == "new" {
				sid, e := profile.NewSessionID()
				if e != nil {
					return e
				}
				if e = c.PrepareSession(sid); e != nil {
					return e
				}
			}
			if prepare {
				return nil
			}
			executable, e := os.Executable()
			if e != nil {
				return e
			}
			return StartTerminal(executable, id, v.Action, v.Mode, a.ProfilesRoot)
		})
	case "/api/cancel":
		var v struct{}
		if DecodeJSON(w, r, &v, 1024) != nil {
			bad(w)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if e := a.op.cancelAndWait(ctx); e != nil {
			http.Error(w, "Не удалось остановить операцию.", http.StatusInternalServerError)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
	case "/api/quit":
		var v struct{}
		if DecodeJSON(w, r, &v, 1024) != nil {
			bad(w)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.Shutdown(ctx); err != nil {
			http.Error(w, "Не удалось завершить соединение.", http.StatusInternalServerError)
			return
		}
		jsonResponse(w, 200, map[string]bool{"ok": true})
		if a.quit != nil {
			go a.quit()
		}
	default:
		http.NotFound(w, r)
	}
}

// restoreProfile separates persisted credential policy from temporary vault
// availability. Re-entering SSH authorizes recovery, not forgetting the vault.
func (a *App) restoreProfile(ctx context.Context, p profile.Settings, m *workerruntime.Manager) (*controller.Controller, bool, error) {
	c, e := controller.NewStored(m, a.bundle, a.store, p.ID, false)
	needs := false
	if e != nil {
		c, e = controller.NewRestored(m, a.bundle, a.store, p.ID)
		if e != nil {
			return nil, false, e
		}
		needs = true
	}
	a.mu.Lock()
	old := a.ctrl
	a.mu.Unlock()
	if old != nil {
		if e = old.Disconnect(ctx); e != nil {
			return nil, false, e
		}
	}
	a.mu.Lock()
	a.ctrl = c
	a.manager = m
	a.id = p.ID
	a.mode = p.Mode
	a.restored = true
	a.needsCredentials = needs
	a.memoryOnly = p.SecretStorage == "memory"
	a.mu.Unlock()
	return c, needs, nil
}

// ListProfiles exposes only validated profile identifiers and non-secret settings.
func ListProfiles(root string, store *profile.Store) []profile.Settings {
	entries, e := os.ReadDir(root)
	if e != nil {
		return []profile.Settings{}
	}
	out := []profile.Settings{}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !profile.ValidID(id) {
			continue
		}
		p, e := store.Load(id)
		if e == nil {
			out = append(out, p)
		}
	}
	return out
}

// Shutdown cancels in-flight work, waits, and only then disconnects the bridge.
func (a *App) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return errors.New("shutdown already in progress")
	}
	a.closing = true
	a.mu.Unlock()
	fail := func(e error) error { a.mu.Lock(); a.closing = false; a.mu.Unlock(); return e }
	if e := a.op.cancelAndWait(ctx); e != nil {
		return fail(e)
	}
	a.mu.Lock()
	c := a.ctrl
	a.mu.Unlock()
	if c != nil {
		if e := c.Disconnect(ctx); e != nil {
			return fail(e)
		}
	}
	return nil
}
