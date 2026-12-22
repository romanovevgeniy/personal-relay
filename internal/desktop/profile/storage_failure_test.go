package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCorruptProfilePreservesCredentials(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, brokenVault{})
	path := filepath.Join(dir, "demo.json")
	for _, raw := range []string{`{"id":"other"}`, "{"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if s.SaveCredentials(Settings{ID: "demo"}, "secret", true) == nil || s.Remove("demo") == nil {
			t.Fatal("overwrote invalid profile")
		}
		if _, err := s.Secret("demo", true); err == nil {
			t.Fatal("stored secret")
		}
		if _, err := s.Secret("demo", false); err == nil {
			t.Fatal("loaded secret")
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != raw {
			t.Fatal("changed file")
		}
	}
	if PrivateDirectory(path) == nil || New(path, brokenVault{}).Save(Settings{ID: "demo"}) == nil {
		t.Fatal("file accepted as directory")
	}
	if PrivateDirectory(filepath.Join(dir, "private")) != nil {
		t.Fatal("private directory")
	}
	if s.PutSecret("../x", "secret", true) == nil {
		t.Fatal("invalid key")
	}
	if _, err := s.Secret("../x", true); err == nil {
		t.Fatal("invalid key")
	}
	if err := s.Save(Settings{ID: "demo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Secret("demo", false); err == nil {
		t.Fatal("offline vault")
	}
}
