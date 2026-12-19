// Package profile stores non-secret settings separately from native credentials.
package profile

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/zalando/go-keyring"
)

var idPattern = regexp.MustCompile(`^[a-z0-9]+(?:[a-z0-9-]*[a-z0-9])?$`)

func ValidID(id string) bool { return len(id) <= 48 && idPattern.MatchString(id) }

type Settings struct {
	Stage         string `json:"stage,omitempty"`
	ID            string `json:"id"`
	Project       string `json:"project"`
	Image         string `json:"image"`
	SessionID     string `json:"sessionId"`
	Host          string `json:"host,omitempty"`
	User          string `json:"user,omitempty"`
	Port          int    `json:"port,omitempty"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	Mode          string `json:"mode,omitempty"`
	APIPort       int    `json:"apiPort,omitempty"`
	TunnelPort    int    `json:"tunnelPort,omitempty"`
	SecretStorage string `json:"storagePolicy,omitempty"`
}
type Vault interface {
	Set(string, string) error
	Get(string) (string, error)
	Delete(string) error
}
type NativeVault struct{}

func (NativeVault) Set(k, v string) error        { return keyring.Set("personal-relay", k, v) }
func (NativeVault) Get(k string) (string, error) { return keyring.Get("personal-relay", k) }
func (NativeVault) Delete(k string) error        { return keyring.Delete("personal-relay", k) }

type Store struct {
	root   string
	vault  Vault
	mu     sync.Mutex
	tx     sync.Mutex
	memory map[string]string
}

func New(root string, v Vault) *Store {
	if v == nil {
		v = NativeVault{}
	}
	return &Store{root: root, vault: v, memory: map[string]string{}}
}
func (s *Store) path(id string) (string, error) {
	if !ValidID(id) {
		return "", errors.New("invalid profile ID")
	}
	return filepath.Join(s.root, id+".json"), nil
}
func (s *Store) Save(p Settings) error {
	path, e := s.path(p.ID)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(s.root, 0700); e != nil {
		return e
	}
	if e = securePath(s.root, true); e != nil {
		return e
	}
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(s.root, ".settings-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = securePath(f.Name(), false); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func (s *Store) Load(id string) (Settings, error) {
	var p Settings
	path, e := s.path(id)
	if e != nil {
		return p, e
	}
	if e = securePath(s.root, true); e != nil {
		return p, e
	}
	if e = securePath(path, false); e != nil {
		return p, e
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return p, e
	}
	e = json.Unmarshal(b, &p)
	if e == nil && p.ID != id {
		return Settings{}, errors.New("profile ID mismatch")
	}
	return p, e
}

// SaveCredentials persists an explicit policy. Legacy settings imply vault.
// A transition away from vault deletes the old entry before changing policy.
func (s *Store) SaveCredentials(p Settings, value string, memoryOnly bool) error {
	s.tx.Lock()
	defer s.tx.Unlock()
	old, err := s.Load(p.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if memoryOnly && err == nil && old.SecretStorage != "memory" {
		if e := s.vault.Delete(p.ID); e != nil && !errors.Is(e, keyring.ErrNotFound) {
			return errors.New("could not remove saved credentials from native storage")
		}
	}
	if memoryOnly {
		p.SecretStorage = "memory"
	} else {
		p.SecretStorage = "vault"
	}
	if e := s.PutSecret(p.ID, value, memoryOnly); e != nil {
		return e
	}
	return s.Save(p)
}
func (s *Store) PutSecret(id, value string, memoryOnly bool) error {
	if !ValidID(id) {
		return errors.New("invalid profile ID")
	}
	if !memoryOnly {
		if e := s.vault.Set(id, value); e != nil {
			return errors.New("native credential storage unavailable; choose memory-only storage explicitly")
		}
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memory[id] = value
	return nil
}
func (s *Store) Secret(id string, memoryOnly bool) (string, error) {
	if !ValidID(id) {
		return "", errors.New("invalid profile ID")
	}
	if !memoryOnly {
		p, e := s.Load(id)
		if e != nil {
			return "", e
		}
		if p.SecretStorage == "memory" {
			return "", errors.New("profile uses memory-only credentials")
		}
		v, e := s.vault.Get(id)
		if e != nil {
			return "", errors.New("native credential storage unavailable")
		}
		return v, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.memory[id]
	if !ok {
		return "", errors.New("memory credential unavailable")
	}
	return v, nil
}

// NewSessionID creates a version 4 UUID suitable for Claude's session flags.
func NewSessionID() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// PrivateDirectory creates and protects a current-user-only directory for local
// owner IPC. Reject a symlink rather than changing another directory's access.
func PrivateDirectory(path string) error {
	if e := os.MkdirAll(path, 0700); e != nil {
		return e
	}
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("unsafe private directory")
	}
	return securePath(path, true)
}

// Remove is called with the application owner lock held. Never erase the
// profile if its vault entry could not be removed.
func (s *Store) Remove(id string) error {
	s.tx.Lock()
	defer s.tx.Unlock()
	p, err := s.Load(id)
	if err != nil {
		return err
	}
	if p.SecretStorage != "memory" {
		if err = s.vault.Delete(id); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return errors.New("could not remove credentials from native storage")
		}
	}
	s.mu.Lock()
	delete(s.memory, id)
	s.mu.Unlock()
	path, err := s.path(id)
	if err != nil {
		return err
	}
	return os.Remove(path)
}
