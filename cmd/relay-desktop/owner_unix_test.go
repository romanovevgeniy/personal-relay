//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOwnerIPCPrivateAndSymlinkRejected(t *testing.T) {
	root := t.TempDir()
	o, e := acquireOwner(root)
	if e != nil {
		t.Fatal(e)
	}
	defer o.Close()
	for _, path := range []string{o.dir, filepath.Join(o.dir, "lock")} {
		st, e := os.Stat(path)
		if e != nil || st.Mode().Perm()&0077 != 0 {
			t.Fatalf("public owner metadata %s %v", path, e)
		}
	}
	unsafeRoot := t.TempDir()
	target := t.TempDir()
	if e = os.Symlink(target, filepath.Join(unsafeRoot, ".desktop-owner")); e != nil {
		t.Fatal(e)
	}
	if _, e = acquireOwner(unsafeRoot); e == nil {
		t.Fatal("followed owner directory symlink")
	}
	another := t.TempDir()
	if e = os.Mkdir(filepath.Join(another, ".desktop-owner"), 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(t.TempDir(), "keep")
	os.WriteFile(file, []byte("keep"), 0600)
	if e = os.Symlink(file, filepath.Join(another, ".desktop-owner", "lock")); e != nil {
		t.Fatal(e)
	}
	if _, e = acquireOwner(another); e == nil {
		t.Fatal("followed lock symlink")
	}
}
