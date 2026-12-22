package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestServerArchive(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  byte
		size  int64
		valid bool
	}{
		{"Dockerfile", tar.TypeReg, 0, true}, {"Dockerfile", tar.TypeSymlink, 0, false}, {"other", tar.TypeReg, 0, false}, {"Dockerfile", tar.TypeReg, 257 << 20, false}, {"Dockerfile", tar.TypeReg, 123, false},
	} {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: tc.name, Typeflag: tc.kind, Size: tc.size}); err != nil {
			t.Fatal(err)
		}
		// Nonzero sizes deliberately omit the payload.
		if tc.size == 0 {
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		assets := fstest.MapFS{"assets/server.tar.gz": {Data: buf.Bytes()}}
		got, err := serverBundle(assets)
		if (err == nil) != tc.valid || tc.valid && !bytes.Equal(got, buf.Bytes()) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	if _, err := serverBundle(fstest.MapFS{"assets/server.tar.gz": {Data: []byte("broken")}}); err == nil {
		t.Fatal("accepted invalid gzip")
	}
}

func TestWorkerImageFiles(t *testing.T) {
	tmp := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, tmp)
	}
	elf := make([]byte, 64)
	copy(elf, "\x7fELF\x02\x01\x01")
	elf[18] = 183
	assets := fstest.MapFS{"assets/worker-arm64": {Data: elf}, "assets/worker-amd64": {Data: elf}}
	for _, arch := range []string{"amd64", "arm64", "unknown"} {
		if _, err := workerContext(assets, arch); err == nil {
			t.Errorf("accepted incomplete %s", arch)
		}
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatalf("partial context leaked: %v %v", entries, err)
	}
	files := map[string][]byte{"relay-worker": elf}
	for _, name := range []string{"Dockerfile", "start.sh", "launch.sh", "xdg-open"} {
		assets["assets/"+name] = &fstest.MapFile{Data: []byte(name)}
		files[filepath.Join("deploy", "worker", name)] = []byte(name)
	}
	dir, err := workerContext(assets, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
