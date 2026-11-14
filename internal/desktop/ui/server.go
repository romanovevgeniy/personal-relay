// Package ui provides the security boundary for the loopback desktop interface.
package ui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const cookieName = "relay_session"

type bootstrapGrant struct {
	expires time.Time
	cleanup func()
}

type Server struct {
	host, origin, bootstrap, session, csrf string
	handler                                http.Handler
	OnBootstrap                            func()
	cookie                                 string
	bootstraps                             map[string]bootstrapGrant
	mu                                     sync.Mutex
}

// New binds the handler to the exact address of an already-created loopback listener.
func New(host string, handler http.Handler) (*Server, error) {
	h, p, err := net.SplitHostPort(host)
	if err != nil || p == "" || net.ParseIP(h) == nil || !net.ParseIP(h).IsLoopback() || handler == nil {
		return nil, errors.New("a loopback listener address is required")
	}
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	session, err := randomToken()
	if err != nil {
		return nil, err
	}
	csrf, err := randomToken()
	if err != nil {
		return nil, err
	}
	return &Server{host: host, origin: "http://" + host, bootstrap: token, session: session, csrf: csrf, handler: handler, cookie: cookieName + "_" + session[:16], bootstraps: map[string]bootstrapGrant{token: {expires: time.Now().Add(2 * time.Minute)}}}, nil
}
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func equal(a, b string) bool {
	return len(a) > 0 && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// BootstrapToken is delivered only in the initial URL fragment, never a query.
func (s *Server) BootstrapToken() string { s.mu.Lock(); defer s.mu.Unlock(); return s.bootstrap }

// IssueBootstrap is called only by the owner-only local IPC service. Grants
// expire independently and do not rotate the session/CSRF used by existing tabs.
func (s *Server) IssueBootstrap(cleanup func()) (string, error) {
	token, e := randomToken()
	if e != nil {
		return "", e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, grant := range s.bootstraps {
		if time.Now().After(grant.expires) {
			delete(s.bootstraps, key)
			if grant.cleanup != nil {
				grant.cleanup()
			}
		}
	}
	if len(s.bootstraps) >= 64 {
		return "", errors.New("too many pending windows")
	}
	s.bootstraps[token] = bootstrapGrant{expires: time.Now().Add(2 * time.Minute), cleanup: cleanup}
	return token, nil
}

// CloseBootstraps removes unconsumed private launch files on clean shutdown.
func (s *Server) CloseBootstraps() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, g := range s.bootstraps {
		delete(s.bootstraps, key)
		if g.cleanup != nil {
			g.cleanup()
		}
	}
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if r.Host != s.host {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/bootstrap" {
		s.exchange(w, r)
		return
	}
	protected := r.URL.Path == "/session" || strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/browser" || strings.HasPrefix(r.URL.Path, "/browser/")
	if protected {
		c, err := r.Cookie(s.cookie)
		if err != nil || !equal(c.Value, s.session) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	}
	// Origin is mandatory for state changes and WebSocket upgrades, and checked if supplied for all requests.
	origin := r.Header.Get("Origin")
	mutation := r.Method != "GET" && r.Method != "HEAD"
	upgrade := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	if (origin != "" && origin != s.origin) || ((mutation || upgrade) && origin != s.origin) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if mutation && (!protected || !equal(r.Header.Get("X-CSRF-Token"), s.csrf)) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/session" {
		if r.Method != "GET" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			CSRF string `json:"csrf"`
		}{s.csrf})
		return
	}
	s.handler.ServeHTTP(w, r)
}
func (s *Server) exchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.Header.Get("Origin") != s.origin {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if DecodeJSON(w, r, &body, 1024) != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	grant, present := s.bootstraps[body.Token]
	valid := present && time.Now().Before(grant.expires)
	delete(s.bootstraps, body.Token)
	initial := equal(body.Token, s.bootstrap)
	if valid && initial {
		s.bootstrap = ""
	}
	s.mu.Unlock()
	// Consume/expire the grant and its private file together. An expired
	// exchange must not detach the cleanup from the pending grant map.
	if present && initial && s.OnBootstrap != nil {
		s.OnBootstrap()
	}
	if present && grant.cleanup != nil {
		grant.cleanup()
	}
	if !valid {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: s.cookie, Value: s.session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		CSRF string `json:"csrf"`
	}{s.csrf})
}

// DecodeJSON rejects excessive bodies, unrecognized fields, and trailing values.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}
