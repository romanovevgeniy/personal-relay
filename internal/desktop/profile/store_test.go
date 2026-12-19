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

type fakeVault struct {
	values                  map[string]string
	failDelete, unavailable bool
	deletes                 int
}

func (v *fakeVault) Set(k, s string) error {
	if v.unavailable {
		return errors.New("unavailable")
	}
	v.values[k] = s
	return nil
}
func (v *fakeVault) Get(k string) (string, error) {
	if v.unavailable {
		return "", errors.New("unavailable")
	}
	s, ok := v.values[k]
	if !ok {
		return "", errors.New("not found")
	}
	return s, nil
}
func (v *fakeVault) Delete(k string) error {
	v.deletes++
	if v.failDelete || v.unavailable {
		return errors.New("delete failed")
	}
	delete(v.values, k)
	return nil
}
func TestCredentialStorageTransitions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	v := &fakeVault{values: map[string]string{}}
	s := New(root, v)
	p := Settings{ID: "p"}
	if err := s.SaveCredentials(p, "old-secret", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCredentials(p, "new-secret", true); err != nil {
		t.Fatal(err)
	}
	if _, ok := v.values["p"]; ok {
		t.Fatal("old native secret remains")
	}
	saved, err := s.Load("p")
	if err != nil || saved.SecretStorage != "memory" {
		t.Fatal(saved, err)
	}
	restarted := New(root, v)
	if _, err := restarted.Secret("p", false); err == nil {
		t.Fatal("restarted with deleted credential")
	}
}
func TestMemoryTransitionDeleteFailureAndUnavailableNewVault(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	v := &fakeVault{values: map[string]string{}}
	s := New(root, v)
	p := Settings{ID: "existing"}
	if err := s.SaveCredentials(p, "old", false); err != nil {
		t.Fatal(err)
	}
	v.failDelete = true
	if err := s.SaveCredentials(p, "new", true); err == nil {
		t.Fatal("ignored delete failure")
	}
	saved, err := s.Load(p.ID)
	if err != nil || saved.SecretStorage != "vault" || v.values[p.ID] != "old" {
		t.Fatal(saved, err)
	}
	v.unavailable = true
	v.failDelete = false
	fresh := Settings{ID: "fresh"}
	before := v.deletes
	if err := s.SaveCredentials(fresh, "memory", true); err != nil {
		t.Fatal(err)
	}
	if v.deletes != before {
		t.Fatal("new memory profile contacted vault")
	}
	if got, err := s.Secret(fresh.ID, true); err != nil || got != "memory" {
		t.Fatal(got, err)
	}
}

func TestMemoryPolicyBlocksStaleVaultEntryAfterRestart(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	v := &fakeVault{values: map[string]string{"p": "old-secret"}}
	s := New(root, v)
	if err := s.Save(Settings{ID: "p", SecretStorage: "memory"}); err != nil {
		t.Fatal(err)
	}
	fresh := New(root, v)
	if _, err := fresh.Secret("p", false); err == nil {
		t.Fatal("memory policy autoloaded stale native credential")
	}
}

func TestRemoveKeepsProfileWhenVaultUnavailable(t *testing.T) {
	s := New(t.TempDir(), brokenVault{})
	p := Settings{ID: "demo", SecretStorage: "vault"}
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(p.ID); err == nil {
		t.Fatal("ignored vault failure")
	}
	if _, err := s.Load(p.ID); err != nil {
		t.Fatal(err)
	}
	p.SecretStorage = "memory"
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSecret(p.ID, "secret", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(p.ID); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := s.Secret(p.ID, true); err == nil {
		t.Fatal("still in memory")
	}
}
