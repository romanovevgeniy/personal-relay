package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func IsPodman(path string) bool { return filepath.Base(path) == "podman" }

func resolveEngine(docker, podman, choice string) (string, error) {
	switch choice {
	case "", "auto":
		if docker != "" && podman != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			version, err := DockerCommand(ctx, docker, "--version").Output()
			if err == nil && strings.HasPrefix(strings.ToLower(string(version)), "podman version ") {
				return podman, nil
			}
		}
		if docker != "" {
			return docker, nil
		}
		if podman != "" {
			return podman, nil
		}
	case "docker":
		if docker != "" {
			return docker, nil
		}
	case "podman":
		if podman != "" {
			return podman, nil
		}
	default:
		return "", errors.New("RELAY_ENGINE: auto, docker, podman")
	}
	return "", errors.New("Docker or Podman CLI unavailable")
}

func localPodman() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	path, _ := resolveCLI(os.Getenv("PATH"), []string{"/usr/bin/podman", "/usr/local/bin/podman"}, false, "podman")
	return path
}

// Podman expands ALL into individual drops and reports the resulting capability
// sets separately. Require both sets to be explicitly empty before normalizing.
func normalizePodman(x *inspect, c Config) error {
	h := &x.HostConfig
	empty := func(b []byte) bool { return string(b) == "null" || string(b) == "[]" }
	if !empty(x.EffectiveCaps) || !empty(x.BoundingCaps) || len(h.CapDrop) == 0 || h.PidMode != "private" || h.UsernsMode != "private" || h.IpcMode != "private" {
		return errors.New("unsafe Podman worker isolation")
	}
	h.CapDrop = []string{"ALL"}
	h.PidMode = ""
	if h.Tmpfs["/tmp"] == "rw,nosuid,nodev,size=256m,rprivate,tmpcopyup" {
		h.Tmpfs["/tmp"] = "rw,nosuid,nodev,size=256m"
	}
	image := c.Image
	if !strings.Contains(image, ":") {
		image += ":latest"
	}
	if x.Config.Image == "localhost/"+image {
		x.Config.Image = c.Image
	}
	env := x.Config.Env[:0]
	for _, v := range x.Config.Env {
		if v != "container=podman" && v != "HOSTNAME=relay" {
			env = append(env, v)
		}
	}
	x.Config.Env = env
	return nil
}
