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
			r.AddCookie(&http.Cookie{Name: cookieName, Value: s.session})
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
