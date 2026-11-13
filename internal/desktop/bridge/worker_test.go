package bridge

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkerAPIAndReverseBrowser(t *testing.T) {
	browser, err := net.Listen("tcp", "127.0.0.1:6080")
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	go func() {
		c, e := browser.Accept()
		if e == nil {
			defer c.Close()
			io.Copy(c, c)
		}
	}()
	a, b := net.Pipe()
	var calls atomic.Int32
	host, err := New(a, true, func(_ context.Context, r Request) (net.Conn, error) {
		if r.Kind != "api" {
			t.Errorf("unexpected request: %+v", r)
		}
		calls.Add(1)
		x, y := net.Pipe()
		go func() {
			defer y.Close()
			req, e := http.ReadRequest(bufio.NewReader(y))
			if e != nil {
				return
			}
			body, _ := io.ReadAll(req.Body)
			if !bytes.Equal(body, []byte("\x00abc\xff")) {
				t.Errorf("body %q", body)
			}
			io.WriteString(y, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: 12\r\n\r\ndata: hi\n\n!!")
		}()
		return x, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Worker(ctx, b) }()
	var c net.Conn
	for i := 0; i < 100; i++ {
		c, err = net.Dial("tcp", "127.0.0.1:3129")
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "POST /v1/messages HTTP/1.1\r\nHost: localhost\r\nContent-Length: 5\r\nConnection: close\r\n\r\n\x00abc\xff")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != "data: hi\n\n!!" {
		t.Fatalf("response %q %v", data, err)
	}
	c.Close()
	if calls.Load() != 1 {
		t.Fatalf("calls: %d", calls.Load())
	}
	stream, err := host.Open(context.Background(), Request{Kind: "local", Target: "browser"})
	if err != nil {
		t.Fatal(err)
	}
	stream.Write([]byte("hello"))
	buf := make([]byte, 5)
	if _, err = io.ReadFull(stream, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("browser: %q %v", buf, err)
	}
	stream.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}
func TestRejectInvalidRequest(t *testing.T) {
	_, c := pair(t, func(context.Context, Request) (net.Conn, error) { t.Error("dial should not run"); return nil, nil })
	for _, target := range []string{"127.0.0.1:443", "example.com:80", "bad host:443"} {
		_, err := c.Open(context.Background(), Request{Kind: "connect", Target: target})
		if err == nil {
			t.Fatalf("accepted %s", target)
		}
	}
}

func TestWorkerConnectForwardsBufferedBytes(t *testing.T) {
	a, b := net.Pipe()
	host, err := New(a, true, func(_ context.Context, r Request) (net.Conn, error) {
		if r.Kind != "connect" || r.Target != "example.com:443" {
			t.Errorf("request: %+v", r)
		}
		x, y := net.Pipe()
		go func() { defer y.Close(); io.Copy(y, y) }()
		return x, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Worker(ctx, b) }()
	var c net.Conn
	for i := 0; i < 100; i++ {
		c, err = net.Dial("tcp", "127.0.0.1:3128")
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	io.WriteString(c, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\nhello")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("response: %v %v", resp, err)
	}
	buf := make([]byte, 5)
	if _, err = io.ReadFull(br, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("payload: %q %v", buf, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestWorkerDoesNotRetryFailedPost(t *testing.T) {
	a, b := net.Pipe()
	var calls atomic.Int32
	host, err := New(a, true, func(context.Context, Request) (net.Conn, error) {
		calls.Add(1)
		x, y := net.Pipe()
		go func() {
			defer y.Close()
			req, e := http.ReadRequest(bufio.NewReader(y))
			if e == nil {
				io.Copy(io.Discard, req.Body)
			}
		}()
		return x, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Worker(ctx, b) }()
	var c net.Conn
	for i := 0; i < 100; i++ {
		c, err = net.Dial("tcp", "127.0.0.1:3129")
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	io.WriteString(c, "POST /v1/messages HTTP/1.1\r\nHost: localhost\r\nContent-Length: 3\r\nConnection: close\r\n\r\nabc")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || resp.StatusCode != 502 {
		t.Fatalf("response: %v %v", resp, err)
	}
	resp.Body.Close()
	if calls.Load() != 1 {
		t.Fatalf("POST sent %d times", calls.Load())
	}
	cancel()
	<-done
}

func TestRelayPreservesReplyAfterHalfClose(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	front, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	backend, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	go relay(front, backend, front)
	go func() {
		data, _ := io.ReadAll(peer)
		if string(data) == "request" {
			peer.Write([]byte("reply"))
		}
		peer.Close()
	}()
	client.SetDeadline(time.Now().Add(time.Second))
	client.Write([]byte("request"))
	client.(*net.TCPConn).CloseWrite()
	got, _ := io.ReadAll(client)
	if string(got) != "reply" {
		t.Fatalf("reply lost: %q", got)
	}
}
