package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	workerruntime "personal-relay/internal/desktop/runtime"
	"strings"
)

//go:embed assets
var releaseAssets embed.FS

func daemonArchitecture(s string) string {
	switch strings.TrimSpace(strings.ToLower(s)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	}
	return ""
}
func validateWorker(b []byte, arch string) error {
	machine := uint16(0)
	switch arch {
	case "amd64":
		machine = 62
	case "arm64":
		machine = 183
	default:
		return errors.New("unsupported Docker architecture")
	}
	if len(b) < 64 || !bytes.Equal(b[:7], []byte{0x7f, 'E', 'L', 'F', 2, 1, 1}) || binary.LittleEndian.Uint16(b[18:20]) != machine {
		return errors.New("worker binary unavailable or invalid")
	}
	return nil
}

// ServerBundle rejects source builds without generated distribution assets.
func ServerBundle() ([]byte, error) {
	return serverBundle(releaseAssets)
}

func serverBundle(assets fs.ReadFileFS) ([]byte, error) {
	b, err := assets.ReadFile("assets/server.tar.gz")
	if err != nil {
		return nil, errors.New("server bundle unavailable; build a desktop distribution")
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("invalid server bundle")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	found := false
	var total int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil || h.Size < 0 {
			return nil, errors.New("invalid server bundle")
		}
		total += h.Size
		if total > 256<<20 {
			return nil, errors.New("server bundle too large")
		}
		if h.Name == "Dockerfile" && h.Typeflag == tar.TypeReg {
			found = true
		}
	}
	if !found {
		return nil, errors.New("invalid server bundle")
	}
	return b, nil
}

func localDockerEndpoint(endpoint string) bool {
	endpoint = strings.TrimSpace(endpoint)
	return strings.HasPrefix(endpoint, "unix:///") || strings.HasPrefix(strings.ToLower(endpoint), "npipe:////./pipe/")
}

// CheckDocker validates a local socket endpoint and asks the actual daemon for its architecture.
func CheckDocker(ctx context.Context) (string, error) {
	_, arch, err := CheckEngine(ctx)
	return arch, err
}

type engineError string

func (e engineError) Error() string { return string(e) }

func CheckEngine(ctx context.Context) (string, string, error) {
	docker, err := workerruntime.ResolveDocker()
	if err != nil {
		return "", "", engineError("Проверьте RELAY_ENGINE и наличие Docker или Podman в PATH.")
	}
	name := "Docker"
	if workerruntime.IsPodman(docker) {
		name = "Podman"
	}
	arch, err := checkDaemon(ctx, docker)
	return name, arch, err
}

func checkDaemon(ctx context.Context, docker string) (string, error) {
	if workerruntime.IsPodman(docker) {
		if os.Getenv("CONTAINER_HOST") != "" || os.Getenv("CONTAINER_CONNECTION") != "" {
			return "", engineError("Для локального Podman снимите CONTAINER_HOST и CONTAINER_CONNECTION.")
		}
		b, err := workerruntime.DockerCommand(ctx, docker, "info", "--format", "{{.Host.Arch}} {{.Host.Security.Rootless}}").Output()
		fields := strings.Fields(string(b))
		if err != nil || len(fields) != 2 || fields[1] != "true" {
			return "", engineError("Нужен локальный Podman без root. Проверьте podman info.")
		}
		arch := daemonArchitecture(fields[0])
		if arch == "" {
			return "", engineError("Архитектура Podman не поддерживается.")
		}
		return arch, nil
	}
	endpoint := os.Getenv("DOCKER_HOST")
	if endpoint == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		b, err := workerruntime.DockerCommand(ctx, docker, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
		if err != nil {
			return "", engineError("Docker недоступен или не запущен")
		}
		endpoint = string(b)
	}
	if !localDockerEndpoint(endpoint) {
		return "", engineError("Нужен локальный Docker через системный сокет")
	}
	output, err := workerruntime.DockerCommand(ctx, docker, "info", "--format", "{{.Architecture}}").Output()
	if err != nil {
		return "", engineError("Docker недоступен или не запущен")
	}
	arch := daemonArchitecture(string(output))
	if arch == "" {
		return "", engineError("архитектура Docker не поддерживается")
	}
	return arch, nil
}

// WorkerContext creates a private, temporary image context for the Docker
// daemon's architecture, which may differ from the desktop process architecture.
// The caller removes the returned directory after Manager.Build completes.
func WorkerContext(ctx context.Context) (string, error) {
	arch, err := CheckDocker(ctx)
	if err != nil {
		return "", err
	}
	return workerContext(releaseAssets, arch)
}

func workerContext(assets fs.ReadFileFS, arch string) (string, error) {
	b, err := assets.ReadFile("assets/worker-" + arch)
	if err != nil {
		return "", errors.New("worker bundle unavailable; build a desktop distribution")
	}
	if err = validateWorker(b, arch); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "personal-relay-worker-")
	if err != nil {
		return "", err
	}
	failed := true
	defer func() {
		if failed {
			os.RemoveAll(dir)
		}
	}()
	if err = os.WriteFile(filepath.Join(dir, "relay-worker"), b, 0700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "deploy", "worker")
	if err = os.MkdirAll(dest, 0700); err != nil {
		return "", err
	}
	for _, name := range []string{"Dockerfile", "start.sh", "launch.sh", "xdg-open"} {
		data, e := assets.ReadFile("assets/" + name)
		if e != nil || len(data) == 0 {
			return "", errors.New("worker image context unavailable")
		}
		if e = os.WriteFile(filepath.Join(dest, name), data, 0700); e != nil {
			return "", e
		}
	}
	failed = false
	return dir, nil
}
