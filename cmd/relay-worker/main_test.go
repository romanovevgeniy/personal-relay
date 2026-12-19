package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

func TestWorkerExit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		code    int
		message string
	}{
		{"success", nil, 0, ""},
		{"failure", errors.New("private diagnostic"), 1, "worker stopped\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr, output bytes.Buffer
			var serving context.Context
			conn := stdio{io.NopCloser(strings.NewReader("request")), nopWriteCloser{&output}}
			code := run(conn, &stderr, func(ctx context.Context, stream io.ReadWriteCloser) error {
				serving = ctx
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				if _, err := io.Copy(stream, stream); err != nil {
					t.Fatal(err)
				}
				return tc.err
			})
			if code != tc.code || stderr.String() != tc.message || output.String() != "request" {
				t.Fatalf("exit %d, stderr %q, stdout %q", code, stderr.String(), output.String())
			}
			if serving == nil || serving.Err() != context.Canceled {
				t.Fatal("signal context still active")
			}
		})
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestStdioClosesBothEnds(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err := (stdio{r, w}).Close(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*os.File{r, w} {
		if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("expected closed pipe, got %v", err)
		}
	}
}
