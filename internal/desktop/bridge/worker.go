package bridge

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

// Worker serves loopback-only proxies, using the bridge for every external request.
func Worker(ctx context.Context, conn io.ReadWriteCloser) error {
	s, err := New(conn, false, func(ctx context.Context, r Request) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:6080")
	})
	if err != nil {
		return err
	}
	defer s.Close()
	proxy, err := net.Listen("tcp", "127.0.0.1:3128")
	if err != nil {
		return errors.New("worker listener unavailable")
	}
	defer proxy.Close()
	api, err := net.Listen("tcp", "127.0.0.1:3129")
	if err != nil {
		return errors.New("worker listener unavailable")
	}
	defer api.Close()
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return s.Open(ctx, Request{Kind: "api"}) }}
	defer tr.CloseIdleConnections()
	target := &url.URL{Scheme: "http", Host: "bridge"}
	rp := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(target); p.Out.Host = p.In.Host; p.Out.GetBody = nil }, Transport: tr, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0), ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}}
	ps := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.URL.Host != r.Host {
			http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		up, e := s.Open(r.Context(), Request{Kind: "connect", Target: r.Host})
		if e != nil {
			http.Error(w, "destination unavailable", http.StatusBadGateway)
			return
		}
		defer up.Close()
		h, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "HTTP/1.1 required", http.StatusHTTPVersionNotSupported)
			return
		}
		c, b, e := h.Hijack()
		if e != nil {
			return
		}
		defer c.Close()
		stop := context.AfterFunc(ctx, func() { c.Close(); up.Close() })
		defer stop()
		go func() {
			select {
			case <-s.Done():
				c.Close()
				up.Close()
			case <-r.Context().Done():
			}
		}()
		if _, e = b.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil {
			return
		}
		if e = b.Flush(); e != nil {
			return
		}
		relay(c, up, b)
	}), ReadHeaderTimeout: 5 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	as := &http.Server{Handler: rp, ReadHeaderTimeout: 5 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	errs := make(chan error, 2)
	go func() { errs <- ps.Serve(proxy) }()
	go func() { errs <- as.Serve(api) }()
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case <-s.Done():
		err = errUnavailable
	case <-errs:
		err = errUnavailable
	}
	ps.Close()
	as.Close()
	return err
}
