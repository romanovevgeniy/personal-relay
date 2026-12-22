package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerProjectValidation(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	comma := filepath.Join(dir, "a,b")
	if err := os.Mkdir(comma, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, comma, filepath.Join(dir, "missing")} {
		if _, err := New(Config{ID: "demo", Image: "worker", Project: path}); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
	if _, err := New(Config{ID: "demo", Image: "-bad", Project: dir}); err == nil {
		t.Fatal("invalid image")
	}
	if _, err := runArgs(Config{}); err == nil {
		t.Fatal("empty settings")
	}
	if _, err := New(Config{ID: "demo", Image: "worker", Project: dir}); err != nil && os.Getuid() != 0 {
		t.Fatal(err)
	}
}
func TestUnavailableDocker(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{Docker: filepath.Join(dir, "missing"), Config: Config{ID: "demo", Image: "worker"}}
	ctx := t.Context()
	if err := m.Build(ctx, dir); err == nil {
		t.Fatal("build")
	}
	if _, err := m.Attach(ctx); err == nil {
		t.Fatal("attach")
	}
	if err := m.Exec(ctx, nil, nil, nil, "true"); err == nil {
		t.Fatal("exec")
	}
	if err := m.Launch(ctx, "d33e23d3-93e0-4421-a4a6-931dfe170681", "new", "api", false, nil, nil, nil); err == nil {
		t.Fatal("launch")
	}
	if err := validateInspect([]byte("[]"), m.Config); err == nil {
		t.Fatal("empty inspect")
	}
	if _, err := resolveDocker("relative", []string{"docker"}, false); err == nil {
		t.Fatal("relative path")
	}
	path := filepath.Join(dir, "docker.exe")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveDocker(dir, nil, true); err != nil || got != path {
		t.Fatal(got, err)
	}
}
