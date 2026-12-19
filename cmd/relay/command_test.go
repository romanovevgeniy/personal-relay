package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"personal-relay/internal/config"
)

func TestServerHealthCommand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Method != "GET" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"api", "both", "subscription"} {
		t.Run(mode, func(t *testing.T) {
			env := map[string]string{"MODE": mode, "LISTEN_ADDR": "invalid", "TUNNEL_ADDR": "invalid"}
			key := "LISTEN_ADDR"
			if mode == "subscription" {
				key = "TUNNEL_ADDR"
			}
			env[key] = ":" + port
			getenv := func(k string) string { return env[k] }
			var stderr bytes.Buffer
			if code := serverCommand([]string{"healthcheck"}, getenv, slog.Default(), &stderr); code != 0 || stderr.Len() != 0 {
				t.Fatalf("healthcheck: %d %q", code, stderr.String())
			}
			env[key] = "invalid"
			if code := serverCommand([]string{"healthcheck"}, getenv, slog.Default(), &stderr); code != 1 || stderr.String() != "healthcheck failed\n" {
				t.Fatalf("invalid address: %d %q", code, stderr.String())
			}
		})
	}
}

func TestServerCommandErrors(t *testing.T) {
	var stderr, logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	env := map[string]string{"MODE": "invalid"}
	getenv := func(k string) string { return env[k] }
	if code := serverCommand([]string{"unknown"}, getenv, logger, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage:") {
		t.Fatalf("usage: %d %q", code, stderr.String())
	}
	if code := serverCommand(nil, getenv, logger, &stderr); code != 1 || !strings.Contains(logs.String(), "configuration invalid") {
		t.Fatalf("config: %d %q", code, logs.String())
	}
}

func TestServerRunListenerLifecycle(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, mode := range []string{"api", "subscription", "both"} {
		t.Run(mode, func(t *testing.T) {
			env := map[string]string{"MODE": mode, "ANTHROPIC_API_KEY": "fixture", "GATEWAY_TOKEN": strings.Repeat("a", 64), "TUNNEL_TOKEN": strings.Repeat("b", 64)}
			c, err := config.Load(func(k string) string { return env[k] })
			if err != nil {
				t.Fatal(err)
			}
			c.ListenAddr, c.TunnelAddr = "127.0.0.1:0", "127.0.0.1:0"
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := run(ctx, c, logger); err != nil {
				t.Fatal(err)
			}
			occupied, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer occupied.Close()
			if mode == "api" {
				c.ListenAddr = occupied.Addr().String()
			} else {
				c.TunnelAddr = occupied.Addr().String()
			}
			if err := run(ctx, c, logger); err == nil {
				t.Fatal("started on occupied port")
			}
		})
	}
}
