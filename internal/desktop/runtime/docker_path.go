package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

// ResolveDocker finds a local Docker CLI even when an OS GUI supplies a minimal PATH.
func ResolveDocker() (string, error) {
	var known []string
	switch goruntime.GOOS {
	case "darwin":
		known = []string{"/usr/local/bin/docker", "/opt/homebrew/bin/docker", "/Applications/Docker.app/Contents/Resources/bin/docker", "/Applications/OrbStack.app/Contents/MacOS/xbin/docker"}
	case "windows":
		if p := os.Getenv("ProgramFiles"); p != "" {
			known = append(known, filepath.Join(p, "Docker", "Docker", "resources", "bin", "docker.exe"))
		}
	default:
		known = []string{"/usr/bin/docker", "/usr/local/bin/docker", "/snap/bin/docker"}
	}
	return resolveDocker(os.Getenv("PATH"), known, goruntime.GOOS == "windows")
}
func resolveDocker(path string, known []string, windows bool) (string, error) {
	name := "docker"
	if windows {
		name = "docker.exe"
	}
	candidates := append([]string(nil), known...)
	for _, dir := range filepath.SplitList(path) {
		if filepath.IsAbs(dir) {
			candidates = append(candidates, filepath.Join(dir, name))
		}
	}
	for _, candidate := range candidates {
		if !filepath.IsAbs(candidate) {
			continue
		}
		st, e := os.Stat(candidate)
		if e == nil && st.Mode().IsRegular() && (windows || st.Mode().Perm()&0111 != 0) {
			return candidate, nil
		}
	}
	return "", errors.New("Docker CLI unavailable")
}

// DockerCommand confines PATH additions to the Docker subprocess, including
// the CLI directory where Docker Desktop or OrbStack installs helpers.
func DockerCommand(ctx context.Context, executable string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable, args...)
	dirs := []string{filepath.Dir(executable)}
	switch goruntime.GOOS {
	case "darwin":
		dirs = append(dirs, "/usr/local/bin", "/opt/homebrew/bin", "/Applications/Docker.app/Contents/Resources/bin", "/Applications/OrbStack.app/Contents/MacOS/xbin")
	case "linux":
		dirs = append(dirs, "/usr/local/bin", "/usr/bin", "/snap/bin")
	}
	env := os.Environ()
	found := false
	for i, item := range env {
		key, value, ok := strings.Cut(item, "=")
		if ok && strings.EqualFold(key, "PATH") {
			env[i] = key + "=" + value + string(os.PathListSeparator) + strings.Join(dirs, string(os.PathListSeparator))
			found = true
			break
		}
	}
	if !found {
		env = append(env, "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
	}
	cmd.Env = env
	return cmd
}
