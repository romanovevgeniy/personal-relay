package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBootstrapFileIsPrivateAndDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "open.html")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := writeBootstrap(path, "127.0.0.1:1234", "secret"); err == nil {
		t.Fatal("overwrote existing file")
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "keep" {
		t.Fatal("existing file changed")
	}
	os.Remove(path)
	_, cleanup, err := writeBootstrap(path, "127.0.0.1:1234", "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("bootstrap file is not private")
	}
	b, err = os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "/#secret") {
		t.Fatal("bootstrap fragment absent")
	}
	cleanup()
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("bootstrap not removed")
	}
}
