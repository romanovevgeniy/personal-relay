package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDockerWithGUIMinimalPath(t *testing.T) {
	dir := t.TempDir()
	known := filepath.Join(dir, "Docker.app", "bin", "docker")
	if err := os.MkdirAll(filepath.Dir(known), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(known, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	got, err := resolveDocker(filepath.Join(dir, "empty"), []string{known}, false)
	if err != nil || got != known {
		t.Fatal(got, err)
	}
	if _, err = resolveDocker("relative", nil, false); err == nil {
		t.Fatal("relative PATH accepted")
	}
	if err = os.Chmod(known, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = resolveDocker("", []string{known}, false); err == nil {
		t.Fatal("non-executable accepted")
	}
}
