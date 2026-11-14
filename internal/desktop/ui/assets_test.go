package ui

import (
	"encoding/binary"
	"testing"
)

func TestWorkerArchitecture(t *testing.T) {
	elf := make([]byte, 64)
	copy(elf, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(elf[18:20], 62)
	if err := validateWorker(elf, "amd64"); err != nil {
		t.Fatal(err)
	}
	if validateWorker(elf, "arm64") == nil || validateWorker([]byte("placeholder"), "amd64") == nil {
		t.Fatal("accepted wrong worker")
	}
	for in, want := range map[string]string{"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64", "s390x": ""} {
		if got := daemonArchitecture(in); got != want {
			t.Fatalf("%s: %s", in, got)
		}
	}
}

func TestDockerEndpointRequiresLocalSocket(t *testing.T) {
	for endpoint, want := range map[string]bool{"unix:///var/run/docker.sock": true, "npipe:////./pipe/docker_engine": true, "ssh://example.com": false, "tcp://127.0.0.1:2375": false, "https://example.com": false, "": false} {
		if got := localDockerEndpoint(endpoint); got != want {
			t.Errorf("%s: %v", endpoint, got)
		}
	}
}
