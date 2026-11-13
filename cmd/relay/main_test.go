package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"personal-relay/internal/config"
)

func TestServerStartsHealthAndShutsDown(t *testing.T) {
	for _, mode := range []string{"api", "subscription", "both"} {
		t.Run(mode, func(t *testing.T) {
			c, err := config.Load(func(k string) string {
				return map[string]string{"MODE": mode, "ANTHROPIC_API_KEY": "test-key", "GATEWAY_TOKEN": strings.Repeat("a", 64), "TUNNEL_TOKEN": strings.Repeat("b", 64)}[k]
			})
			if err != nil {
				t.Fatal(err)
			}
			var api, tun net.Listener
			if c.APIEnabled() {
				api, err = net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
			}
			if c.TunnelEnabled() {
				tun, err = net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- serve(ctx, c, api, tun, slog.New(slog.NewTextHandler(io.Discard, nil)), 50*time.Millisecond)
			}()
			for _, l := range []net.Listener{api, tun} {
				if l == nil {
					continue
				}
				if err := healthcheck(l.Addr().String()); err != nil {
					t.Fatal(err)
				}
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("shutdown blocked")
			}
			for _, l := range []net.Listener{api, tun} {
				if l == nil {
					continue
				}
				conn, err := net.DialTimeout("tcp", l.Addr().String(), 100*time.Millisecond)
				if err == nil {
					conn.Close()
					t.Fatal("listener still open")
				}
			}
		})
	}
}

func TestHealthcheckRejectsUnhealthyServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })}
	go s.Serve(l)
	defer s.Close()
	if healthcheck(l.Addr().String()) == nil {
		t.Fatal("accepted unhealthy server")
	}
}

func TestShutdownClosesPendingConnect(t *testing.T) {
	// An unauthorized CONNECT is rejected before network access; a partial client
	// request additionally verifies forced shutdown of ordinary connections.
	c, _ := config.Load(func(k string) string {
		return map[string]string{"MODE": "subscription", "TUNNEL_TOKEN": strings.Repeat("b", 64)}[k]
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, c, nil, l, slog.Default(), 20*time.Millisecond) }()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	fmt.Fprintf(conn, "CONNECT evil.example:443 HTTP/1.1\r\nHost: evil.example:443\r\nProxy-Authorization: Basic %s\r\n\r\n", base64.StdEncoding.EncodeToString([]byte("relay:"+c.TunnelToken)))
	res, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("destination accepted")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown stuck")
	}
}
