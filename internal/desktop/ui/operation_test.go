package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOperationRejectsDuplicatesAndWaitsForCancellation(t *testing.T) {
	var op operation
	started := make(chan struct{})
	done := make(chan struct{})
	if err := op.start("installing", func(ctx context.Context) error { close(started); <-ctx.Done(); close(done); return ctx.Err() }); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := op.start("other", func(context.Context) error { return nil }); !errors.Is(err, errBusy) {
		t.Fatalf("duplicate accepted: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := op.cancelAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	default:
		t.Fatal("returned before operation stopped")
	}
	if op.snapshot().Busy {
		t.Fatal("still busy")
	}
}
func TestOperationNeverReturnsInternalErrors(t *testing.T) {
	var op operation
	if err := op.start("connect", func(context.Context) error { return errors.New("secret password") }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := op.wait(ctx); err != nil {
		t.Fatal(err)
	}
	if got := op.snapshot().Error; got == "" || got == "secret password" {
		t.Fatalf("unsafe error: %q", got)
	}
}

func TestOperationReportsActualSafeFailureStage(t *testing.T) {
	var op operation
	if err := op.start("installing", func(context.Context) error { op.progress("building"); return errors.New("private fixture secret") }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := op.wait(ctx); err != nil {
		t.Fatal(err)
	}
	got := op.snapshot().Error
	if !strings.Contains(got, "локальн") || strings.Contains(got, "secret") {
		t.Fatalf("unexpected error: %s", got)
	}
}
