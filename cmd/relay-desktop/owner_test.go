package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSingleOwnerReopenAndDeadOwner(t *testing.T) {
	root := t.TempDir()
	first, e := acquireOwner(root)
	if e != nil || !first.primary() {
		t.Fatalf("first owner: %v", e)
	}
	second, e := acquireOwner(root)
	if e != nil || second.primary() {
		t.Fatalf("duplicate owner: %v", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go first.serve(ctx, func(path string) error { _, _, e := writeBootstrap(path, "127.0.0.1:1234", "fixture-token"); return e })
	target := filepath.Join(t.TempDir(), "reopen.html")
	if e = second.reopen(ctx, target); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(target)
	if e != nil || !strings.Contains(string(data), "fixture-token") {
		t.Fatal("reopen failed", e)
	}
	first.Close()
	// Stale IPC files must never keep the OS lock alive or authenticate a new owner.
	os.WriteFile(filepath.Join(second.dir, "response-stale"), []byte(`{"ok":true}`), 0600)
	next, e := acquireOwner(root)
	if e != nil || !next.primary() {
		t.Fatalf("dead owner blocked restart: %v", e)
	}
	defer next.Close()
}
func TestConcurrentOwnerElection(t *testing.T) {
	root := t.TempDir()
	results := make(chan *desktopOwner, 12)
	failures := make(chan error, 12)
	for range 12 {
		go func() {
			o, e := acquireOwner(root)
			if e != nil {
				failures <- e
				results <- nil
				return
			}
			results <- o
		}()
	}
	count := 0
	var owners []*desktopOwner
	for range 12 {
		o := <-results
		if o != nil {
			owners = append(owners, o)
			if o.primary() {
				count++
			}
		}
	}
	for _, o := range owners {
		defer o.Close()
	}
	if count != 1 {
		t.Fatalf("owners=%d errors=%d", count, len(failures))
	}
}
func TestOwnerRejectsUnsafeIPCNamesAndBoundsRequests(t *testing.T) {
	o, e := acquireOwner(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer o.Close()
	called := false
	os.WriteFile(filepath.Join(o.dir, "request-../../bad"), []byte("{}"), 0600)
	os.WriteFile(filepath.Join(o.dir, "request-"+strings.Repeat("a", 32)), []byte(strings.Repeat("x", 9000)), 0600)
	o.poll(func(string) error { called = true; return nil })
	if called {
		t.Fatal("unbounded or malformed IPC request accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	client, _ := acquireOwner(filepath.Dir(o.dir))
	if client.primary() {
		t.Fatal("duplicate")
	}
	if client.reopen(ctx, filepath.Join(t.TempDir(), "unused")) == nil {
		t.Fatal("stale response accepted")
	}
}
