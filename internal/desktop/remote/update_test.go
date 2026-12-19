package remote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUpdateVersions(t *testing.T) {
	for _, s := range []string{"", ServerVersion, "1", "99.0.0", "0.00.1", "0.0.1-beta", "0.0.1\n", "-1.0.0"} {
		if CanUpdate(s) {
			t.Errorf("unsafe update from %q", s)
		}
	}
	if !CanUpdate(Legacy) || !CanUpdate("0.0.10") {
		t.Fatal("older releases should be eligible")
	}
}

// Run the actual transaction in an isolated directory with a recording Docker
// substitute. No root privileges, daemon or external network required.
func TestUpdateTransaction(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux deployment script")
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	tw.Close()
	gz.Close()
	for _, scenario := range []string{"commit", "abort", "eof", "start", "stale", "foreign", "build", "health", "changed-env", "subscription"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Chmod(root, 0700); err != nil {
				t.Fatal(err)
			}
			write := func(path, data string, mode os.FileMode) {
				if err := os.WriteFile(filepath.Join(root, path), []byte(data), mode); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(root, "demo"), 0700); err != nil {
				t.Fatal(err)
			}
			write("demo/owner", "personal-relay-desktop:demo\n", 0600)
			mode := "both"
			if scenario == "subscription" {
				mode = "subscription"
			}
			settings := "MODE=" + mode + "\nRELAY_DEPLOYMENT=container\nTUNNEL_POLICY=public-https\nTUNNEL_TOKEN=test\n"
			env := settings
			if mode == "both" {
				settings += "GATEWAY_TOKEN=test\n"
				env += "ANTHROPIC_API_KEY=private\nGATEWAY_TOKEN=test\n"
			}
			if scenario == "changed-env" {
				env += "EXTRA=1\n"
			}
			write("demo/env", env, 0600)
			write("docker", `#!/bin/sh
echo "$*" >> "$ROOT/log"
case "$1" in
 ps) if [ "$2" = -aq ]; then echo old; fi ;;
 inspect) case "$3" in
  *owner*) if [ "$CASE" = foreign ]; then echo other; else echo demo; fi ;;
  *Running*) echo true ;;
  *version*) if [ "$CASE" = stale ]; then echo 9.0.0; fi ;;
  esac ;;
 port) case "$3" in 8081/tcp) echo 127.0.0.1:28081 ;; 8080/tcp) echo 127.0.0.1:28080 ;; esac ;;
 build) [ "$CASE" != build ] ;;
 create) echo candidate ;;
 start) [ "$2" != candidate ] || [ "$CASE" != start ] ;;
 exec) [ "$CASE" != health ] ;;
esac
`, 0700)
			write("ss", "#!/bin/sh\nexit 0\n", 0700)
			write("sleep", "#!/bin/sh\nexit 0\n", 0700)
			script := strings.NewReplacer("/opt/personal-relay-desktop", "$ROOT", ". /etc/os-release", "ID=ubuntu; VERSION_ID=24.04").Replace(provisionScript)
			uid := fmt.Sprint(os.Getuid())
			script = strings.ReplaceAll(script, " = 0 ]", " = "+uid+" ]")
			script = strings.ReplaceAll(script, " = 0:600 ]", " = "+uid+":600 ]")
			decision := "commit\n"
			if scenario == "abort" {
				decision = "abort\n"
			} else if scenario == "eof" {
				decision = ""
			}
			cmd := exec.Command("sh", "-c", script)
			cmd.Env = []string{"ROOT=" + root, "CASE=" + scenario, "PATH=" + root + ":/usr/bin:/bin"}
			cmd.Stdin = strings.NewReader("demo\n28080\n28081\nupdate:" + mode + ":legacy\n" + base64.StdEncoding.EncodeToString([]byte(settings)) + "\n" + base64.StdEncoding.EncodeToString(archive.Bytes()) + "\n" + decision)
			out, err := cmd.CombinedOutput()
			log, _ := os.ReadFile(filepath.Join(root, "log"))
			calls := string(log)
			after, _ := os.ReadFile(filepath.Join(root, "demo/env"))
			if string(after) != env || strings.Contains(calls, "private") {
				t.Fatal("configuration changed or leaked")
			}
			switch scenario {
			case "commit", "subscription":
				if err != nil || !strings.Contains(calls, "personal-relay.version="+ServerVersion) || !strings.Contains(calls, "rm -f relay-desktop-demo-rollback") || !strings.Contains(string(out), "RELAY_READY") {
					t.Fatalf("%v %s %s", err, out, calls)
				}
				if strings.Contains(calls, "-p 127.0.0.1:28080:8080") != (mode == "both") {
					t.Fatal("incorrect ports")
				}
			case "abort", "eof", "health", "start":
				if err == nil || !strings.Contains(calls, "rm -f candidate") || !strings.Contains(calls, "start relay-desktop-demo") {
					t.Fatalf("missing rollback: %s %s", out, calls)
				}
			default:
				if err == nil || strings.Contains(calls, "stop old") {
					t.Fatalf("unexpected switch: %s %s", out, calls)
				}
			}
		})
	}
}
