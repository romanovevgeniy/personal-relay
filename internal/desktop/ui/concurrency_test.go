package ui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestConcurrentBeginAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var app App
		var group sync.WaitGroup
		var accepted, started atomic.Int32
		for range 32 {
			group.Go(func() {
				w := httptest.NewRecorder()
				app.begin(w, "connecting", func(ctx context.Context) error {
					started.Add(1)
					app.op.progress("recovering")
					<-ctx.Done()
					return ctx.Err()
				})
				switch w.Code {
				case http.StatusAccepted:
					accepted.Add(1)
				case http.StatusConflict:
				default:
					t.Errorf("begin returned %d", w.Code)
				}
			})
		}
		group.Wait()
		synctest.Wait()
		if accepted.Load() != 1 || started.Load() != 1 || app.op.snapshot().Phase != "recovering" {
			t.Errorf("accepted %d, started %d, state %+v", accepted.Load(), started.Load(), app.op.snapshot())
		}
		for range 16 {
			group.Go(func() {
				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest("POST", "/api/cancel", strings.NewReader("{}")))
				if w.Code != http.StatusOK {
					t.Errorf("cancel returned %d", w.Code)
				}
			})
		}
		group.Wait()
		if state := app.op.snapshot(); state.Busy || state.Error == "" {
			t.Fatalf("after cancellation: %+v", state)
		}
		if err := app.op.start("checking", func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err := app.op.wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		if state := app.op.snapshot(); state != (operationState{Phase: "checking"}) {
			t.Fatalf("stale state: %+v", state)
		}
	})
}

func TestShutdownTimeoutAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var app App
		release := make(chan struct{})
		if err := app.op.start("saving", func(ctx context.Context) error {
			<-ctx.Done()
			<-release
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		first := make(chan error, 1)
		go func() { first <- app.Shutdown(ctx) }()
		synctest.Wait()
		if err := app.Shutdown(t.Context()); err == nil {
			t.Error("duplicate shutdown accepted")
		}
		w := httptest.NewRecorder()
		app.begin(w, "checking", func(context.Context) error { return nil })
		if w.Code != http.StatusConflict {
			t.Errorf("begin during shutdown: %d", w.Code)
		}
		if err := <-first; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("shutdown: %v", err)
		}
		if !app.op.snapshot().Busy {
			t.Error("cleanup still pending but operation marked idle")
		}
		close(release)
		if err := app.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		if app.op.snapshot().Busy {
			t.Fatal("operation survived shutdown")
		}
	})
}

func TestConcurrentReopenCleanup(t *testing.T) {
	s, err := New("127.0.0.1:12345", http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	var cleaned, success atomic.Int32
	token, err := s.IssueBootstrap(func() { cleaned.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			r := httptest.NewRequest("POST", s.origin+"/bootstrap", strings.NewReader(`{"token":"`+token+`"}`))
			r.Header.Set("Origin", s.origin)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			switch w.Code {
			case http.StatusOK:
				success.Add(1)
			case http.StatusForbidden:
			default:
				t.Errorf("exchange returned %d", w.Code)
			}
		})
	}
	group.Wait()
	s.CloseBootstraps()
	if success.Load() != 1 || cleaned.Load() != 1 {
		t.Fatalf("successful exchanges %d, cleanup calls %d", success.Load(), cleaned.Load())
	}
}
