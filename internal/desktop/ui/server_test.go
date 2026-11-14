package ui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSessionBoundary(t *testing.T) {
	s, err := New("127.0.0.1:12345", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, origin string, cookie *http.Cookie, csrf string, body io.Reader) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:12345"+path, body)
		r.Host = "127.0.0.1:12345"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/api/status", "", nil, "", nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := call("POST", "/bootstrap", "http://evil.example", nil, "", strings.NewReader(`{"token":"`+s.BootstrapToken()+`"}`)); w.Code != 403 {
		t.Fatal(w.Code)
	}
	b, _ := json.Marshal(map[string]string{"token": s.BootstrapToken()})
	w := call("POST", "/bootstrap", "http://127.0.0.1:12345", nil, "", bytes.NewReader(b))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal(cookies)
	}
	var response struct {
		CSRF string `json:"csrf"`
	}
	if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.CSRF == "" {
		t.Fatal(w.Body.String())
	}
	if w := call("POST", "/bootstrap", "http://127.0.0.1:12345", nil, "", bytes.NewReader(b)); w.Code != 403 {
		t.Fatal("token reused", w.Code)
	}
	if w := call("POST", "/api/action", "http://127.0.0.1:12345", cookies[0], "", nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := call("POST", "/api/action", "http://evil.example", cookies[0], response.CSRF, nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := call("POST", "/api/action", "http://127.0.0.1:12345", cookies[0], response.CSRF, nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("GET", "http://evil.example/api/status", nil)
	r.Host = "evil.example"
	r.AddCookie(cookies[0])
	wr := httptest.NewRecorder()
	s.ServeHTTP(wr, r)
	if wr.Code != 403 {
		t.Fatal(wr.Code)
	}
}
func TestBoundedJSON(t *testing.T) {
	var v struct {
		Value string `json:"value"`
	}
	for _, input := range []string{`{"unknown":1}`, `{"value":"` + strings.Repeat("x", 1024) + `"}`, `{"value":"ok"} {}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(input))
		if DecodeJSON(httptest.NewRecorder(), r, &v, 128) == nil {
			t.Fatal("accepted invalid body")
		}
	}
}
func TestOriginValidation(t *testing.T) {
	if _, err := New("0.0.0.0:1234", http.NotFoundHandler()); err == nil {
		t.Fatal("non-loopback accepted")
	}
	if _, err := New(net.JoinHostPort("127.0.0.1", "1234"), http.NotFoundHandler()); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserProxyStripsCredentials(t *testing.T) {
	proxy := BrowserProxy(func(ctx context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			req, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				return
			}
			if req.URL.Path != "/vnc.html" || req.Header.Get("Cookie") != "" || req.Header.Get("X-CSRF-Token") != "" {
				t.Errorf("unexpected request %s %v", req.URL.Path, req.Header)
			}
			io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 15\r\n\r\nbrowser fixture")
		}()
		return client, nil
	})
	r := httptest.NewRequest("GET", "http://127.0.0.1/browser/vnc.html", nil)
	r.Header.Set("Cookie", "relay_session=private")
	r.Header.Set("X-CSRF-Token", "private")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "browser fixture" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestBrowserUpgradeRequiresSessionAndOrigin(t *testing.T) {
	called := false
	s, err := New("127.0.0.1:12345", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(204) }))
	if err != nil {
		t.Fatal(err)
	}
	req := func(origin string, authenticated bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://127.0.0.1:12345/browser/websockify", nil)
		r.Host = "127.0.0.1:12345"
		r.Header.Set("Upgrade", "websocket")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if authenticated {
			r.AddCookie(&http.Cookie{Name: s.cookie, Value: s.session})
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := req("http://127.0.0.1:12345", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := req("http://evil.example", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := req("", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := req("http://127.0.0.1:12345", true); w.Code != 204 || !called {
		t.Fatal(w.Code)
	}
}

func TestReopenBootstrapKeepsExistingSessionAndExpires(t *testing.T) {
	s, _ := New("127.0.0.1:23456", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	exchange := func(token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:23456/bootstrap", strings.NewReader(`{"token":"`+token+`"}`))
		r.Header.Set("Origin", "http://127.0.0.1:23456")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	first := exchange(s.BootstrapToken())
	cookie := first.Result().Cookies()[0]
	token, e := s.IssueBootstrap(nil)
	if e != nil {
		t.Fatal(e)
	}
	second := exchange(token)
	if second.Code != 200 || second.Result().Cookies()[0].Value != cookie.Value {
		t.Fatal("reopen replaced existing session")
	}
	if exchange(token).Code != 403 {
		t.Fatal("reopen replay accepted")
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:23456/api/status", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatal("first UI lost authentication")
	}
	expiredCleaned := false
	expired, _ := s.IssueBootstrap(func() { expiredCleaned = true })
	s.mu.Lock()
	entry := s.bootstraps[expired]
	entry.expires = time.Now().Add(-time.Second)
	s.bootstraps[expired] = entry
	s.mu.Unlock()
	if exchange(expired).Code != 403 {
		t.Fatal("expired bootstrap accepted")
	}
	if !expiredCleaned {
		t.Fatal("expired exchange lost private file cleanup")
	}
	other, _ := New("127.0.0.1:34567", http.NotFoundHandler())
	if other.cookie == s.cookie {
		t.Fatal("cross-dir session cookie collision")
	}
}
