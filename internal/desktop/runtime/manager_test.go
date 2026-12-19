package runtime

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRunArgsIsolated(t *testing.T) {
	c := Config{ID: "abc", Project: "/tmp/project", Image: "worker:test", UID: 1001, GID: 1002}
	a, e := runArgs(c)
	if e != nil {
		t.Fatal(e)
	}
	s := strings.Join(a, " ")
	for _, want := range []string{"--network none", "--cap-drop ALL", "no-new-privileges", "1001:1002", "src=relay-desktop-abc-home,dst=/home/relay", "src=/tmp/project,dst=/workspace"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in %s", want, s)
		}
	}
	for _, bad := range []string{"--privileged", "docker.sock", "-p "} {
		if strings.Contains(s, bad) {
			t.Fatal(s)
		}
	}
}
func workerFixture() (Config, inspect) {
	c := Config{ID: "abc", Project: "/tmp/project", Image: "worker:test", UID: 1000, GID: 1000}
	v := inspect{Config: inspectConfig{Image: c.Image, User: "1000:1000", WorkingDir: "/workspace", Entrypoint: []string{"/usr/local/bin/start.sh"}, Env: []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/home/relay", "DISPLAY=:99", "HTTPS_PROXY=http://127.0.0.1:3128", "HTTP_PROXY=http://127.0.0.1:3128", "NO_PROXY=127.0.0.1,localhost"}, Labels: map[string]string{"personal-relay.profile": "abc"}}, HostConfig: hostConfig{NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}, Tmpfs: map[string]string{"/tmp": "rw,nosuid,nodev,size=256m"}}, Mounts: []mount{{Type: "volume", Name: "relay-desktop-abc-home", Destination: "/home/relay", RW: true}, {Type: "bind", Source: c.Project, Destination: "/workspace", RW: true}}}
	return c, v
}
func TestInspectRejectsUnsafe(t *testing.T) {
	c, v := workerFixture()
	b, _ := json.Marshal([]inspect{v})
	if e := validateInspect(b, c); e != nil {
		t.Fatal(e)
	}
	v.HostConfig.SecurityOpt = append(v.HostConfig.SecurityOpt, "seccomp=unconfined")
	b, _ = json.Marshal([]inspect{v})
	if e := validateInspect(b, c); e == nil {
		t.Fatal("accepted disabled seccomp")
	}
	v.HostConfig.SecurityOpt = []string{"no-new-privileges"}
	v.HostConfig.NetworkMode = "host"
	b, _ = json.Marshal([]inspect{v})
	if e := validateInspect(b, c); e == nil {
		t.Fatal("accepted host network")
	}
	v.HostConfig.NetworkMode = "none"
	v.Mounts = append(v.Mounts, mount{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"})
	b, _ = json.Marshal([]inspect{v})
	if e := validateInspect(b, c); e == nil {
		t.Fatal("accepted extra mount")
	}
}
func TestLaunchModeCannotExceedProfile(t *testing.T) {
	for _, tc := range []struct {
		profile, choice string
		ok              bool
	}{{"both", "api", true}, {"both", "subscription", true}, {"api", "api", true}, {"subscription", "subscription", true}, {"subscription", "api", false}, {"api", "subscription", false}, {"both", "both", false}} {
		if AllowedLaunchMode(tc.profile, tc.choice) != tc.ok {
			t.Fatalf("%+v", tc)
		}
	}
}
