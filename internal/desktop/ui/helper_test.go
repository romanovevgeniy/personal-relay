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
