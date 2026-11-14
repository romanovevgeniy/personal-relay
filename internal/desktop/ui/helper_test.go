package ui

import (
	"context"
	"path/filepath"
	"testing"

	"personal-relay/internal/desktop/profile"
)

func TestHelperArguments(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		valid bool
	}{
		{[]string{"--terminal", "demo", "new", "api"}, true},
		{[]string{"--terminal", "../demo", "new", "api"}, false},
		{[]string{"--terminal", "demo", "other", "api"}, false},
		{[]string{"--terminal", "demo", "new", "both"}, false},
		{[]string{"--terminal", "demo", "new", "api", "extra"}, false},
	} {
		_, _, _, err := helperArguments(tc.args)
		if (err == nil) != tc.valid {
			t.Errorf("%v: %v", tc.args, err)
		}
	}
}
func TestTerminalRejectsUnapprovedMode(t *testing.T) {
	store := profile.New(filepath.Join(t.TempDir(), "profiles"), nil)
	if err := store.Save(profile.Settings{ID: "demo", Mode: "subscription"}); err != nil {
		t.Fatal(err)
	}
	if err := RunTerminal(context.Background(), []string{"--terminal", "demo", "new", "api"}, store); err == nil || err.Error() != "launch mode unavailable" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTerminalProfileRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles with spaces")
	got, err := TerminalProfileRoot([]string{"--terminal", "demo", "resume", "subscription", "--profiles-root", root}, "unused")
	if err != nil || got != root {
		t.Fatalf("%q %v", got, err)
	}
	for _, path := range []string{"relative/path", "/tmp/bad\npath"} {
		if _, err := TerminalProfileRoot([]string{"--terminal", "demo", "resume", "subscription", "--profiles-root", path}, "unused"); err == nil {
			t.Fatal("accepted invalid root")
		}
	}
}
