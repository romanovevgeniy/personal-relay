package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"personal-relay/internal/config"
	"personal-relay/internal/gateway"
	"personal-relay/internal/tunnel"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	os.Exit(serverCommand(os.Args[1:], os.Getenv, logger, os.Stderr))
}

func serverCommand(args []string, getenv func(string) string, logger *slog.Logger, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "healthcheck" {
		addr := getenv("LISTEN_ADDR")
		if getenv("MODE") == "subscription" {
			addr = getenv("TUNNEL_ADDR")
			if addr == "" {
				addr = ":8081"
			}
		} else if addr == "" {
			addr = ":8080"
		}
		if err := healthcheck(addr); err != nil {
			fmt.Fprintln(stderr, "healthcheck failed")
			return 1
		}
		return 0
	}
	if len(args) > 0 {
		fmt.Fprintln(stderr, "usage: relay [healthcheck]")
		return 2
	}
	c, err := config.Load(getenv)
	if err != nil {
		logger.Error("configuration invalid", "reason", err.Error())
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, c, logger); err != nil {
		logger.Error("service stopped unexpectedly")
		return 1
	}
	return 0
}

func run(ctx context.Context, c config.Config, logger *slog.Logger) error {
	var api, tun net.Listener
	var err error
	if c.APIEnabled() {
		api, err = net.Listen("tcp", c.ListenAddr)
		if err != nil {
			return err
		}
		defer api.Close()
	}
	if c.TunnelEnabled() {
		tun, err = net.Listen("tcp", c.TunnelAddr)
		if err != nil {
			return err
		}
		defer tun.Close()
	}
	return serve(ctx, c, api, tun, logger, 30*time.Second)
}

func serve(ctx context.Context, c config.Config, api, tun net.Listener, logger *slog.Logger, grace time.Duration) error {
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	var servers []*http.Server
	errs := make(chan error, 2)
	start := func(l net.Listener, h http.Handler) {
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return base }}
		servers = append(servers, srv)
		go func() { errs <- srv.Serve(l) }()
	}
	if api != nil {
		h, err := gateway.New(gateway.Options{APIKey: c.APIKey, Token: c.GatewayToken, MaxBodyBytes: c.MaxBodyBytes, MaxConcurrent: c.MaxConcurrent, RequestTimeout: c.RequestTimeout, HeaderTimeout: c.HeaderTimeout, Logger: logger})
		if err != nil {
			return err
		}
		start(api, h)
	}
	var p *tunnel.Proxy
	if tun != nil {
		var err error
		p, err = tunnel.New(tunnel.Options{Token: c.TunnelToken, Policy: c.TunnelPolicy, MaxConcurrent: c.MaxConcurrent, Lifetime: c.RequestTimeout})
		if err != nil {
			return err
		}
		defer p.Close()
		start(tun, p)
	}
	logger.Info("service ready", "mode", c.Mode)
	var result error
	select {
	case <-ctx.Done():
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
	}
	// Hijacked CONNECT sockets are outside http.Server's shutdown tracking.
	if p != nil {
		p.Close()
	}
	drain, cancelDrain := context.WithTimeout(context.Background(), grace)
	defer cancelDrain()
	var wg sync.WaitGroup
	for _, srv := range servers {
		wg.Add(1)
		go func() { defer wg.Done(); _ = srv.Shutdown(drain); _ = srv.Close() }()
	}
	wg.Wait()
	cancel()
	logger.Info("service stopped")
	return result
}

func healthcheck(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New("unhealthy")
	}
	return nil
}
