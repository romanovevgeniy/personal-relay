package bridge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

func pair(t *testing.T, dial DialFunc) (*Session, *Session) {
	t.Helper()
	a, b := net.Pipe()
	s, err := New(a, true, dial)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(b, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); c.Close() })
	return s, c
}
func TestConcurrentBinaryStreams(t *testing.T) {
	_, c := pair(t, func(_ context.Context, r Request) (net.Conn, error) {
		a, b := net.Pipe()
		go func() { defer b.Close(); io.Copy(b, b) }()
		return a, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s, err := c.Open(context.Background(), Request{Kind: "connect", Target: "example.com:443"})
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			data := bytes.Repeat([]byte{0, byte(i), 255, 10}, 1024)
			go s.Write(data)
			got := make([]byte, len(data))
			if _, err := io.ReadFull(s, got); err != nil || !bytes.Equal(data, got) {
				t.Errorf("stream mismatch: %v", err)
			}
		}(i)
	}
	wg.Wait()
}
func TestDeniedDestination(t *testing.T) {
	_, c := pair(t, func(context.Context, Request) (net.Conn, error) { return nil, errors.New("secret detail") })
	_, err := c.Open(context.Background(), Request{Kind: "connect", Target: "example.com:443"})
	if err == nil || bytes.Contains([]byte(err.Error()), []byte("secret")) {
		t.Fatalf("expected generic refusal, got %v", err)
	}
}
func TestDisconnectClosesSession(t *testing.T) {
	s, c := pair(t, nil)
	c.Close()
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("session did not close")
	}
}
func TestOpenCancellation(t *testing.T) {
	_, c := pair(t, func(ctx context.Context, _ Request) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Open(ctx, Request{Kind: "api"})
	if err == nil {
		t.Fatal("expected cancellation")
	}
}

func TestHandshakeOverrunRejected(t *testing.T) {
	a, b := net.Pipe()
	s, err := New(a, true, func(context.Context, Request) (net.Conn, error) { t.Error("unexpected dial"); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	m, err := yamux.Client(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	c, err := m.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	_, _ = c.Write(bytes.Repeat([]byte("x"), 1025))
	var one [1]byte
	if _, err = c.Read(one[:]); err == nil {
		t.Fatal("oversized handshake accepted")
	}
}
