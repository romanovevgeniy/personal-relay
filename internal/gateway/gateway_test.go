package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const token = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type synchronizedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *synchronizedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}
func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

func options() Options {
	return Options{APIKey: "upstream-secret", Token: token, MaxBodyBytes: 33554432, MaxConcurrent: 8, RequestTimeout: time.Minute, HeaderTimeout: time.Second, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}
func proxy(t *testing.T, fn http.HandlerFunc, edit func(*Options)) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(fn)
	t.Cleanup(up.Close)
	u, _ := url.Parse(up.URL)
	o := options()
	if edit != nil {
		edit(&o)
	}
	h, err := newGateway(o, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}
func request(t *testing.T, client *http.Client, method, target, body string, headers http.Header) *http.Response {
	t.Helper()
	r, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header = headers
	res, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}
func auth() http.Header { return http.Header{"Authorization": []string{"Bearer " + token}} }
func body(t *testing.T, r *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTransparentForwardingAndHeaders(t *testing.T) {
	payload := `{"tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"private code"}],"future_field":42}`
	s := proxy(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) != payload || r.URL.RawQuery != "beta=true" {
			t.Error("changed payload/query")
		}
		if r.Header.Get("X-Api-Key") != "upstream-secret" || r.Header.Get("Authorization") != "" {
			t.Error("wrong upstream credentials")
		}
		for _, h := range []string{"Cookie", "Forwarded", "X-Forwarded-For", "X-Forwarded-Arbitrary", "Proxy-Authorization", "X-Hop"} {
			if r.Header.Get(h) != "" {
				t.Errorf("leaked %s", h)
			}
		}
		if r.Header.Get("Anthropic-Version") != "version" || r.Header.Get("Anthropic-Beta") != "future-beta" {
			t.Error("lost protocol headers")
		}
		w.Header().Set("Request-Id", "upstream-id")
		w.Header().Set("Retry-After", "7")
		w.Header().Set("Set-Cookie", "bad")
		w.Header().Set("X-Api-Key", "bad")
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"type":"rate_limit_error"}}`)
	}, nil)
	h := auth()
	h.Set("x-api-key", token)
	h.Set("Anthropic-Version", "version")
	h.Set("Anthropic-Beta", "future-beta")
	for _, k := range []string{"Cookie", "Forwarded", "X-Forwarded-For", "X-Forwarded-Arbitrary", "Proxy-Authorization", "X-Hop"} {
		h.Set(k, "sensitive")
	}
	h.Set("Connection", "X-Hop")
	res := request(t, s.Client(), "POST", s.URL+"/v1/messages?beta=true", payload, h)
	if res.StatusCode != 429 || res.Header.Get("Request-Id") != "upstream-id" || res.Header.Get("Retry-After") != "7" || res.Header.Get("Set-Cookie") != "" || res.Header.Get("X-Api-Key") != "" {
		t.Fatal("response changed or leaked headers")
	}
	if body(t, res) != `{"error":{"type":"rate_limit_error"}}` {
		t.Fatal("changed error body")
	}
}

func TestAuthRoutesAndLimits(t *testing.T) {
	var calls atomic.Int32
	s := proxy(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); io.WriteString(w, "ok") }, func(o *Options) { o.MaxBodyBytes = 4 })
	for _, tc := range []struct {
		method, path, payload string
		h                     http.Header
		status                int
	}{
		{"GET", "/healthz", "", nil, 200}, {"POST", "/v1/messages", "", nil, 401},
		{"POST", "/v1/messages", "", http.Header{"X-Api-Key": {token}}, 200},
		{"POST", "/v1/messages", "", http.Header{"Authorization": {"Bearer " + token}, "X-Api-Key": {"other"}}, 401},
		{"POST", "/v1/messages", "", http.Header{"Authorization": {"Bearer " + token, "Bearer " + token}}, 401},
		{"POST", "/v1/messages", "", http.Header{"Authorization": {"Bearer " + token}, "Connection": {"Authorization"}}, 401},
		{"GET", "/v1/models?limit=1000", "", auth(), 200}, {"GET", "/v1/models/test-model", "", auth(), 200},
		{"POST", "/v1/messages/count_tokens", "{}", auth(), 200}, {"GET", "/v1/messages", "", auth(), 405},
		{"POST", "/v1/files", "", auth(), 404}, {"POST", "/v1/../v1/messages", "", auth(), 404},
		{"POST", "/v1/%6dessages", "", auth(), 404}, {"GET", "/v1/models/a%2Fb", "", auth(), 404},
		{"POST", "/v1/messages", "12345", auth(), 413}, {"POST", "/v1/messages", "1234", auth(), 200},
	} {
		t.Run(tc.method+tc.path+tc.payload, func(t *testing.T) {
			r := request(t, s.Client(), tc.method, s.URL+tc.path, tc.payload, tc.h)
			if r.StatusCode != tc.status {
				t.Fatalf("got %d want %d", r.StatusCode, tc.status)
			}
		})
	}
	if calls.Load() != 5 {
		t.Fatalf("unexpected upstream calls %d", calls.Load())
	}
}

func TestSSEFlushAndClientCancellation(t *testing.T) {
	canceled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	first := "event: future_event\ndata: {\"delta\":\"tool-part\"}\n\n"
	s := proxy(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, first)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-release:
		}
	}, nil)
	r, err := http.NewRequest("POST", s.URL+"/v1/messages", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Header = auth()
	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(first))
	if _, err := io.ReadFull(res.Body, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != first {
		t.Fatal("changed SSE")
	}
	res.Body.Close()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream not canceled")
	}
}

func TestConcurrencyAndTimeout(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	s := proxy(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}, func(o *Options) { o.MaxConcurrent = 1; o.RequestTimeout = 200 * time.Millisecond })
	done := make(chan int, 1)
	go func() {
		r, _ := http.NewRequest("POST", s.URL+"/v1/messages", nil)
		r.Header = auth()
		res, err := s.Client().Do(r)
		if err != nil {
			done <- 0
			return
		}
		defer res.Body.Close()
		done <- res.StatusCode
	}()
	<-entered
	res := request(t, s.Client(), "POST", s.URL+"/v1/messages", "", auth())
	if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" {
		t.Fatal("concurrency not bounded")
	}
	if status := <-done; status != 504 {
		t.Fatalf("timeout status=%d", status)
	}
}

func TestNoRedirectOrRetryAndPrivateLogs(t *testing.T) {
	var calls atomic.Int32
	var logs synchronizedBuffer
	s := proxy(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", "https://example.com/")
		w.WriteHeader(307)
	}, func(o *Options) { o.Logger = slog.New(slog.NewJSONHandler(&logs, nil)) })
	client := s.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r := request(t, client, "POST", s.URL+"/v1/messages?private-query=xyz", "private-code", auth())
	if r.StatusCode != 307 || calls.Load() != 1 {
		t.Fatal("redirect/retry")
	}
	r.Body.Close()
	// A subsequent health request orders completion of the earlier handler's logging.
	request(t, client, "GET", s.URL+"/healthz", "", nil).Body.Close()
	for _, secret := range []string{token, "upstream-secret", "private-code", "private-query", "xyz"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("log leaked %s", secret)
		}
	}
}

func TestUpstreamHeaderTimeoutReturns504(t *testing.T) {
	s := proxy(t, func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body); <-r.Context().Done() }, func(o *Options) { o.HeaderTimeout = 30 * time.Millisecond })
	res := request(t, s.Client(), "POST", s.URL+"/v1/messages", "{}", auth())
	if res.StatusCode != 504 {
		t.Fatalf("header timeout status %d", res.StatusCode)
	}
}

func TestTransportErrorIsSanitizedAndNotRetried(t *testing.T) {
	var calls atomic.Int32
	var logs synchronizedBuffer
	o := options()
	o.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	u, _ := url.Parse("http://unused")
	h, err := newGateway(o, u, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, fmt.Errorf("transport leaked private-code %s %s", token, o.APIKey)
	}))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("private-code"))
	r.Header = auth()
	h.ServeHTTP(w, r)
	if w.Code != 502 || calls.Load() != 1 {
		t.Fatal("bad transport error handling")
	}
	for _, s := range []string{"private-code", token, o.APIKey} {
		if strings.Contains(w.Body.String(), s) || strings.Contains(logs.String(), s) {
			t.Fatal("leaked transport details")
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUnknownLengthBodyLimitedBeforeUpstream(t *testing.T) {
	var called atomic.Bool
	s := proxy(t, func(w http.ResponseWriter, r *http.Request) { called.Store(true) }, func(o *Options) { o.MaxBodyBytes = 4 })
	r, _ := http.NewRequestWithContext(context.Background(), "POST", s.URL+"/v1/messages", bufio.NewReader(strings.NewReader("12345")))
	r.Header = auth()
	res, err := s.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 413 || called.Load() {
		t.Fatal("oversize body reached upstream")
	}
}

func TestRequestOutcomeBeforeCleanup(t *testing.T) {
	for _, kind := range []string{"success", "client_cancel", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			var logs synchronizedBuffer
			o := options()
			o.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
			o.RequestTimeout = 20 * time.Millisecond
			parent, cancelParent := context.WithCancel(context.Background())
			defer cancelParent()
			var upstreamCtx context.Context
			u, _ := url.Parse("http://local-fixture")
			h, err := newGateway(o, u, roundTripFunc(func(r *http.Request) (*http.Response, error) {
				upstreamCtx = r.Context()
				switch kind {
				case "client_cancel":
					cancelParent()
					return nil, r.Context().Err()
				case "timeout":
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody, Request: r}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("{}")).WithContext(parent)
			r.Header = auth()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			var entry struct {
				Aborted bool `json:"aborted"`
				Status  int  `json:"status"`
			}
			if err := json.Unmarshal([]byte(logs.String()), &entry); err != nil {
				t.Fatal(err)
			}
			if entry.Aborted != (kind != "success") {
				t.Fatalf("incorrect outcome: %s", logs.String())
			}
			if kind == "success" && entry.Status != 200 {
				t.Fatal("success status changed")
			}
			if kind == "timeout" && entry.Status != 504 {
				t.Fatal("timeout status changed")
			}
			if upstreamCtx == nil || upstreamCtx.Err() == nil {
				t.Fatal("request context was not released")
			}
		})
	}
}
