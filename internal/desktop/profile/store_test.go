package profile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type brokenVault struct{}

func (brokenVault) Set(string, string) error   { return errors.New("offline") }
func (brokenVault) Get(string) (string, error) { return "", errors.New("offline") }
func (brokenVault) Delete(string) error        { return errors.New("offline") }

func TestStoreRejectsUnsafeIDsAndProtectsSettings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	s := New(root, brokenVault{})
	for _, id := range []string{"../escape", "", "a/b", "-bad"} {
		if err := s.Save(Settings{ID: id}); err == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	p := Settings{ID: "profile-1", Project: "/tmp/project", SessionID: "d33e23d3-93e0-4421-a4a6-931dfe170681"}
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(p.ID)
	if err != nil || got != p {
		t.Fatalf("load: %#v %v", got, err)
	}
	for path, mode := range map[string]os.FileMode{root: 0700, filepath.Join(root, p.ID+".json"): 0600} {
		st, e := os.Stat(path)
		if e != nil || st.Mode().Perm() != mode {
			t.Fatalf("%s: %v %v", path, st, e)
		}
	}
}
func TestVaultFailureRequiresExplicitMemorySelection(t *testing.T) {
	s := New(t.TempDir(), brokenVault{})
	if err := s.PutSecret("p", "secret", false); err == nil {
		t.Fatal("silently fell back")
	}
	if err := s.PutSecret("p", "secret", true); err != nil {
		t.Fatal(err)
	}
	v, err := s.Secret("p", true)
	if err != nil || v != "secret" {
		t.Fatalf("%q %v", v, err)
	}
	if _, err = s.Secret("p", false); err == nil {
		t.Fatal("unexpected native success")
	}
}
func TestNewSessionIDIsStableFormatAndUnique(t *testing.T) {
	a, e := NewSessionID()
	if e != nil {
		t.Fatal(e)
	}
	b, e := NewSessionID()
	if e != nil || a == b || len(a) != 36 || a[14] != '4' || !contains("89ab", a[19]) {
		t.Fatalf("invalid IDs %q %q %v", a, b, e)
	}
}
func contains(s string, c byte) bool {
	for i := range s {
		if s[i] == c {
			return true
		}
	}
	return false
}
