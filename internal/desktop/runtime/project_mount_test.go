package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWSLProjectIdentity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const distro = "Ubuntu-24.04"
	id := strings.Repeat("a", 64)
	project := filepath.Join(root, distro, id)
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	source := desktopWSLPrefix + distro + "/" + id
	other := t.TempDir()
	for _, tc := range []struct {
		name, source, project, distro string
		want                          bool
	}{
		{"same directory", source, project, distro, true},
		{"other directory", source, other, distro, false},
		{"unknown distro", source, project, "", false},
		{"different distro", source, project, "Debian", false},
		{"missing project", source, filepath.Join(other, "absent"), distro, false},
		{"unmounted", desktopWSLPrefix + distro + "/" + strings.Repeat("b", 64), project, distro, false},
		{"unexpected prefix", "/other/" + distro + "/" + id, project, distro, false},
		{"path traversal", source + "/../" + id, project, distro, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchesWSLProject(tc.source, tc.project, tc.distro, root); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("symlink", func(t *testing.T) {
		link := strings.Repeat("c", 64)
		if err := os.Symlink(project, filepath.Join(root, distro, link)); err != nil {
			t.Skip(err)
		}
		if matchesWSLProject(desktopWSLPrefix+distro+"/"+link, project, distro, root) {
			t.Fatal("accepted symlink")
		}
	})
}
