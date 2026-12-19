package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"personal-relay/internal/desktop/bridge"
)

type stdio struct {
	io.ReadCloser
	io.WriteCloser
}

func (s stdio) Close() error {
	s.ReadCloser.Close()
	return s.WriteCloser.Close()
}

func run(conn io.ReadWriteCloser, stderr io.Writer, serve func(context.Context, io.ReadWriteCloser) error) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if serve(ctx, conn) != nil {
		io.WriteString(stderr, "worker stopped\n")
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(stdio{os.Stdin, os.Stdout}, os.Stderr, bridge.Worker))
}
