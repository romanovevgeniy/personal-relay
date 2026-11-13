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

type readFailConn struct{ net.Conn }

func (c readFailConn) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func TestRelayErrorReleasesIncomingSlot(t *testing.T) {
	peers := make(chan net.Conn, 1)
	server, client := pair(t, func(context.Context, Request) (net.Conn, error) {
		a, b := net.Pipe()
		peers <- b
		return readFailConn{a}, nil
	})
	c, err := client.Open(context.Background(), Request{Kind: "api"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer := <-peers
	defer peer.Close()
	deadline := time.After(time.Second)
	for len(server.slots) != 0 {
		select {
		case <-deadline:
			t.Fatal("relay error retained slot")
		default:
			time.Sleep(time.Millisecond)
		}
	}
}
func TestCanceledOpenCancelsRemoteDial(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	_, client := pair(t, func(ctx context.Context, _ Request) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := client.Open(ctx, Request{Kind: "api"}); done <- err }()
	<-started
	cancel()
	<-done
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("remote dial was not canceled")
	}
}
func TestHandshakeAndDialShareDeadline(t *testing.T) {
	a, b := net.Pipe()
	ended := make(chan time.Time, 1)
	server, err := New(a, true, func(ctx context.Context, _ Request) (net.Conn, error) {
		<-ctx.Done()
		ended <- time.Now()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	client, err := yamux.Client(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	c, err := client.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	start := time.Now()
	c.Write([]byte("{"))
	time.Sleep(2800 * time.Millisecond)
	c.Write([]byte("\"kind\":\"api\"}\n"))
	select {
	case end := <-ended:
		if end.Sub(start) > 5700*time.Millisecond {
			t.Fatalf("dial expired too late: %v", end.Sub(start))
		}
	case <-time.After(3500 * time.Millisecond):
		t.Fatal("combined deadline exceeded")
	}
}

func TestPipelinedPayloadPreserved(t *testing.T) {
	a, b := net.Pipe()
	server, err := New(a, true, func(context.Context, Request) (net.Conn, error) {
		time.Sleep(50 * time.Millisecond)
		x, y := net.Pipe()
		go func() { defer y.Close(); io.Copy(y, y) }()
		return x, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	client, err := yamux.Client(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	c, err := client.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	payload := bytes.Repeat([]byte{0, 255, 10, 7}, 2048)
	go func() { c.Write(append([]byte("{\"kind\":\"api\"}\n"), payload...)) }()
	var ack [1]byte
	if _, err = io.ReadFull(c, ack[:]); err != nil || ack[0] != 1 {
		t.Fatalf("ack: %v %v", ack, err)
	}
	got := make([]byte, len(payload))
	if _, err = io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("payload lost: %v", err)
	}
}
func TestIncomingSlotsBoundedAndReleased(t *testing.T) {
	started := make(chan struct{}, 32)
	server, client := pair(t, func(ctx context.Context, _ Request) (net.Conn, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{}, 32)
	for range 32 {
		go func() { client.Open(ctx, Request{Kind: "api"}); done <- struct{}{} }()
	}
	for range 32 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("failed to fill slots")
		}
	}
	if len(server.slots) != 32 {
		t.Fatalf("slots=%d", len(server.slots))
	}
	extra, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if _, err := client.Open(extra, Request{Kind: "api"}); err == nil {
		t.Fatal("33rd stream accepted")
	}
	cancel()
	for range 32 {
		<-done
	}
	deadline := time.After(time.Second)
	for len(server.slots) > 0 {
		select {
		case <-deadline:
			t.Fatalf("slots retained: %d", len(server.slots))
		default:
			time.Sleep(time.Millisecond)
		}
	}
}
