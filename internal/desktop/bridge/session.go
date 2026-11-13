package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
)

type Request struct {
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
}
type DialFunc func(context.Context, Request) (net.Conn, error)
type Session struct {
	mux    *yamux.Session
	conn   io.ReadWriteCloser
	ctx    context.Context
	cancel context.CancelFunc
	dial   DialFunc
	server bool
	slots  chan struct{}
}

var errUnavailable = errors.New("bridge unavailable")

func New(conn io.ReadWriteCloser, server bool, dial DialFunc) (*Session, error) {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	var m *yamux.Session
	var err error
	if server {
		m, err = yamux.Server(conn, cfg)
	} else {
		m, err = yamux.Client(conn, cfg)
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{mux: m, conn: conn, ctx: ctx, cancel: cancel, dial: dial, server: server, slots: make(chan struct{}, 32)}
	go func() { <-m.CloseChan(); cancel(); conn.Close() }()
	go s.accept()
	return s, nil
}
func (s *Session) Done() <-chan struct{} { return s.mux.CloseChan() }
func (s *Session) Close() error          { s.cancel(); err := s.mux.Close(); s.conn.Close(); return err }
func valid(r Request, server bool) bool {
	if !server {
		return r.Kind == "local" && r.Target == "browser"
	}
	if r.Kind == "api" {
		return r.Target == ""
	}
	if r.Kind != "connect" {
		return false
	}
	h, p, e := net.SplitHostPort(r.Target)
	if e != nil || p != "443" || net.ParseIP(h) != nil || len(h) > 253 || h == "" {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
func (s *Session) Open(ctx context.Context, r Request) (net.Conn, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !valid(r, !s.server) {
		return nil, errUnavailable
	}
	payload, err := json.Marshal(r)
	if err != nil || len(payload)+1 > 1024 {
		return nil, errUnavailable
	}
	type openResult struct {
		conn net.Conn
		err  error
	}
	result := make(chan openResult)
	go func() {
		c, err := s.mux.Open()
		select {
		case result <- openResult{c, err}:
		case <-ctx.Done():
			if c != nil {
				c.Close()
			}
		}
	}()
	var c net.Conn
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-result:
		c, err = r.conn, r.err
	}
	if err != nil {
		return nil, errUnavailable
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()); c.Close() })
	defer stop()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = c.Write(append(payload, '\n')); err == nil {
		var b [1]byte
		_, err = io.ReadFull(c, b[:])
		if err == nil && b[0] != 1 {
			err = errUnavailable
		}
	}
	if err != nil || ctx.Err() != nil {
		c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errUnavailable
	}
	c.SetDeadline(time.Time{})
	return c, nil
}
func (s *Session) accept() {
	for {
		c, err := s.mux.Accept()
		if err != nil {
			return
		}
		select {
		case s.slots <- struct{}{}:
			go func() { defer func() { <-s.slots }(); s.handle(c) }()
		default:
			c.Close()
		}
	}
}
func (s *Session) handle(c net.Conn) {
	defer c.Close()
	deadline := time.Now().Add(5 * time.Second)
	c.SetDeadline(deadline)
	r := bufio.NewReaderSize(c, 1024)
	line, err := r.ReadSlice('\n')
	if err != nil || len(line) > 1024 {
		return
	}
	var req Request
	d := json.NewDecoder(strings.NewReader(string(line)))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(&struct{}{}) != io.EOF || !valid(req, s.server) || s.dial == nil {
		c.Write([]byte{0})
		return
	}
	ctx, cancel := context.WithDeadline(s.ctx, deadline)
	defer cancel()
	// A pending Open sends no application data until its acknowledgement. Read
	// ahead so a peer FIN cancels the dial promptly; retain any pipelined bytes.
	type readResult struct {
		data []byte
		err  error
	}
	reads := make(chan readResult, 1)
	dialFinished := make(chan struct{})
	go func() {
		var data []byte
		buf := make([]byte, 1024)
		for {
			if len(data) == len(buf) {
				<-dialFinished
				reads <- readResult{data, nil}
				return
			}
			n, e := r.Read(buf[len(data):])
			data = append(data, buf[len(data):len(data)+n]...)
			if e != nil {
				if ne, ok := e.(net.Error); !ok || !ne.Timeout() {
					cancel()
				}
				reads <- readResult{data, e}
				return
			}
		}
	}()
	up, err := s.dial(ctx, req)
	close(dialFinished)
	// Stop the read-ahead goroutine before transferring ownership to relay.
	c.SetReadDeadline(time.Now())
	read := <-reads
	c.SetReadDeadline(deadline)
	if err != nil || up == nil {
		c.Write([]byte{0})
		return
	}
	defer up.Close()
	if ctx.Err() != nil {
		return
	}
	if read.err != nil {
		if ne, ok := read.err.(net.Error); !ok || !ne.Timeout() {
			return
		}
	}
	if _, err = c.Write([]byte{1}); err != nil {
		return
	}
	c.SetDeadline(time.Time{})
	stop := context.AfterFunc(s.ctx, func() { c.Close(); up.Close() })
	defer stop()
	relay(c, up, io.MultiReader(bytes.NewReader(read.data), r))
}
func relay(a, b net.Conn, fromA io.Reader) {
	done := make(chan error, 2)
	copySide := func(dst net.Conn, src io.Reader) {
		_, err := io.Copy(dst, src)
		if err == nil {
			if c, ok := dst.(interface{ CloseWrite() error }); ok {
				err = c.CloseWrite()
			} else {
				err = dst.Close()
			}
		}
		done <- err
	}
	go copySide(b, fromA)
	go copySide(a, b)
	for range 2 {
		if <-done != nil {
			a.SetDeadline(time.Now())
			b.SetDeadline(time.Now())
			a.Close()
			b.Close()
		}
	}
	a.Close()
	b.Close()
}
