package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopReopenWithoutBrowser(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := cliBrowser(filepath.Join(t.TempDir(), "profiles")); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	root := cliFixture(t, `{"state":"ready","id":"p-01"}`)
	dir := filepath.Dir(root)
	if err := run([]string{"--backend", "--data-dir", dir, "--no-open"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"cli", "--data-dir", dir, "browser"}); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"window", "browser"} {
		paths, err := filepath.Glob(filepath.Join(dir, ".desktop-owner", prefix+"-*.html"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("%s: %v %v", prefix, paths, err)
		}
		b, err := os.ReadFile(paths[0])
		if err != nil || !bootstrapURL.Match(b) {
			t.Fatalf("invalid reopen file: %v", err)
		}
	}
	for _, args := range [][]string{{"--bad"}, {"unexpected"}, {"--terminal", "invalid"}, {"--data-dir", dir}} {
		if err := run(args); err == nil {
			t.Errorf("unexpected success: %v", args)
		}
	}
}
