// Package gateway relays the native Anthropic protocol without interpreting JSON.
package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Options struct {
	APIKey, Token                 string
	MaxBodyBytes                  int64
	MaxConcurrent                 int
	RequestTimeout, HeaderTimeout time.Duration
	Logger                        *slog.Logger
}

// New always uses the real HTTPS upstream. There is no runtime upstream override.
func New(o Options) (http.Handler, error) {
	u, _ := url.Parse("https://api.anthropic.com")
	return newGateway(o, u, nil)
}

func newGateway(o Options, target *url.URL, transport http.RoundTripper) (http.Handler, error) {
	if o.APIKey == "" || o.Token == "" || o.MaxBodyBytes <= 0 || o.MaxConcurrent <= 0 || o.RequestTimeout <= 0 || o.HeaderTimeout <= 0 {
		return nil, errors.New("invalid gateway options")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if transport == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		tr.DisableCompression = true
		tr.ResponseHeaderTimeout = o.HeaderTimeout
		tr.TLSHandshakeTimeout = 10 * time.Second
		tr.MaxConnsPerHost = o.MaxConcurrent
		transport = tr
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			stripSensitive(p.Out.Header)
			p.Out.Header.Set("X-Api-Key", o.APIKey)
			p.Out.Host = target.Host
			p.Out.GetBody = nil
		},
		Transport: transport, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0),
		ModifyResponse: func(r *http.Response) error { stripResponse(r.Header); return nil },
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// The request deadline may have just expired; allow the error itself
			// to reach the client rather than writing to an expired socket.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
			status := http.StatusBadGateway
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(r.Context().Err(), context.DeadlineExceeded) {
				status = http.StatusGatewayTimeout
			}
			writeError(w, status, "upstream unavailable")
		},
	}
	slots := make(chan struct{}, o.MaxConcurrent)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Method == "GET" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		start := time.Now()
		id := requestID()
		rec := &recorder{ResponseWriter: w}
		route := routeMethod(r)
		var release context.CancelFunc
		defer func() {
			p := recover()
			// Observe the completed operation before canceling its context for
			// cleanup; our own cleanup is not a client disconnect or timeout.
			aborted := p != nil || r.Context().Err() != nil
			if release != nil {
				release()
			}
			o.Logger.Info("request", "id", id, "method", safeMethod(r.Method), "route", routeLabel(r), "status", rec.status, "duration_ms", time.Since(start).Milliseconds(), "aborted", aborted)
			if p != nil {
				panic(p)
			}
		}()
		rec.Header().Set("X-Relay-Request-Id", id)
		if !authorized(r, o.Token) {
			writeError(rec, 401, "invalid gateway credential")
			return
		}
		if route == "" {
			writeError(rec, 404, "route not found")
			return
		}
		if r.Method != route {
			rec.Header().Set("Allow", route)
			writeError(rec, 405, "method not allowed")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			rec.Header().Set("Retry-After", "1")
			writeError(rec, 429, "too many active requests")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), o.RequestTimeout)
		release = cancel
		r = r.WithContext(ctx)
		rc := http.NewResponseController(rec)
		defer rc.SetWriteDeadline(time.Time{})
		// Header and total write deadlines also bound clients that stop reading.
		_ = rc.SetReadDeadline(time.Now().Add(min(30*time.Second, o.RequestTimeout)))
		_ = rc.SetWriteDeadline(time.Now().Add(o.RequestTimeout))
		if r.ContentLength > o.MaxBodyBytes {
			writeError(rec, 413, "request body too large")
			return
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, o.MaxBodyBytes+1))
		r.Body.Close()
		if int64(len(b)) > o.MaxBodyBytes {
			writeError(rec, 413, "request body too large")
			return
		}
		if err != nil {
			writeError(rec, 400, "could not read request body")
			return
		}
		_ = rc.SetReadDeadline(time.Time{})
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.ContentLength = int64(len(b))
		r.GetBody = nil
		// Ignore client Content-Length and Connection nomination of protocol headers.
		r.Header.Del("Content-Length")
		rp.ServeHTTP(rec, r)
	}), nil
}

var modelPath = regexp.MustCompile(`^/v1/models/[A-Za-z0-9._-]+$`)

func routeMethod(r *http.Request) string {
	if r.URL.IsAbs() || r.URL.RawPath != "" || strings.Contains(r.URL.Path, "\\") {
		return ""
	}
	switch r.URL.Path {
	case "/healthz":
		return "GET"
	case "/v1/messages", "/v1/messages/count_tokens":
		return "POST"
	case "/v1/models":
		return "GET"
	}
	if modelPath.MatchString(r.URL.Path) {
		return "GET"
	}
	return ""
}
func routeLabel(r *http.Request) string {
	if routeMethod(r) == "" {
		return "unknown"
	}
	if modelPath.MatchString(r.URL.Path) {
		return "/v1/models/{id}"
	}
	return r.URL.Path
}
func safeMethod(m string) string {
	switch m {
	case "GET", "POST", "PUT", "DELETE", "HEAD", "OPTIONS", "PATCH", "CONNECT":
		return m
	}
	return "OTHER"
}

func authorized(r *http.Request, token string) bool {
	for _, v := range r.Header.Values("Connection") {
		for _, n := range strings.Split(v, ",") {
			switch strings.ToLower(strings.TrimSpace(n)) {
			case "authorization", "x-api-key", "anthropic-version", "anthropic-beta", "anthropic-workspace-id":
				return false
			}
		}
	}
	a, k := r.Header.Values("Authorization"), r.Header.Values("X-Api-Key")
	if len(a) > 1 || len(k) > 1 || len(a)+len(k) == 0 {
		return false
	}
	check := func(s string) bool {
		x, y := sha256.Sum256([]byte(s)), sha256.Sum256([]byte(token))
		return subtle.ConstantTimeCompare(x[:], y[:]) == 1
	}
	if len(a) == 1 {
		scheme, value, ok := strings.Cut(a[0], " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || !check(value) {
			return false
		}
	}
	if len(k) == 1 && !check(k[0]) {
		return false
	}
	return true
}
func stripSensitive(h http.Header) {
	for k := range h {
		lower := strings.ToLower(k)
		if lower == "authorization" || lower == "x-api-key" || lower == "cookie" || lower == "proxy-authorization" || lower == "forwarded" || strings.HasPrefix(lower, "x-forwarded-") {
			h.Del(k)
		}
	}
}
func stripResponse(h http.Header) {
	for _, k := range []string{"Set-Cookie", "Authorization", "X-Api-Key", "Proxy-Authorization"} {
		h.Del(k)
	}
}
func writeError(w http.ResponseWriter, status int, message string) {
	kind := "invalid_request_error"
	switch status {
	case 401:
		kind = "authentication_error"
	case 429:
		kind = "rate_limit_error"
	case 502, 504:
		kind = "api_error"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": message}})
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
func (r *recorder) WriteHeader(s int) {
	if r.status == 0 {
		r.status = s
	}
	r.ResponseWriter.WriteHeader(s)
}
func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(200)
	}
	return r.ResponseWriter.Write(b)
}
func requestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "unavailable"
	}
	return hex.EncodeToString(b[:])
}
