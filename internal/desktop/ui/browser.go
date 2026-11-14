package ui

import (
	"context"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

// BrowserProxy forwards noVNC HTTP and WebSocket connections through the worker
// bridge. The enclosing Server must protect this handler with session and Origin.
func BrowserProxy(dial func(context.Context) (net.Conn, error)) http.Handler {
	target := &url.URL{Scheme: "http", Host: "127.0.0.1:6080"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }}
	proxy.Director = func(r *http.Request) {
		r.URL.Scheme = target.Scheme
		r.URL.Host = target.Host
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/browser")
		if r.URL.Path == "" {
			r.URL.Path = "/"
		}
		r.URL.RawPath = ""
		r.Host = target.Host
		r.Header.Del("Cookie")
		r.Header.Del("Authorization")
		r.Header.Del("X-CSRF-Token")
		r.Header.Del("X-Forwarded-For")
		r.Header.Del("Forwarded")
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "Защищённый браузер недоступен. Подключитесь снова.", http.StatusBadGateway)
	}
	return proxy
}
