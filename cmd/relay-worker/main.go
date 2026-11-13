package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"personal-relay/internal/desktop/bridge"
)

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { os.Stdin.Close(); return os.Stdout.Close() }
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if bridge.Worker(ctx, stdio{}) != nil {
		io.WriteString(os.Stderr, "worker stopped\n")
		os.Exit(1)
	}
}
