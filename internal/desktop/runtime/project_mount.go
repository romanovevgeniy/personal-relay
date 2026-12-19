package runtime

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const desktopWSLPrefix = "/run/desktop/mnt/host/wsl/docker-desktop-bind-mounts/"

var desktopWSLID = regexp.MustCompile("^[0-9a-f]{64}$")

func matchesProject(source, project string) bool {
	if source == project {
		return true
	}
	if runtime.GOOS != "linux" || !strings.HasPrefix(source, desktopWSLPrefix) {
		return false
	}
	return matchesWSLProject(source, project, os.Getenv("WSL_DISTRO_NAME"), "/mnt/wsl/docker-desktop-bind-mounts")
}

// Docker Desktop exposes the same bind mount under a different root inside
// WSL. The generated mount ID identifies a candidate, not the project itself.
func matchesWSLProject(source, project, distro, root string) bool {
	suffix, ok := strings.CutPrefix(source, desktopWSLPrefix)
	if !ok || distro == "" || distro == "." || distro == ".." {
		return false
	}
	name, id, ok := strings.Cut(suffix, "/")
	if !ok || name != distro || !desktopWSLID.MatchString(id) {
		return false
	}
	path := filepath.Join(root, name, id)
	// Reject symlinks anywhere along the Desktop-managed path.
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return false
	}
	mount, err := os.Stat(path)
	if err != nil || !mount.IsDir() {
		return false
	}
	dir, err := os.Stat(project)
	return err == nil && os.SameFile(mount, dir)
}
