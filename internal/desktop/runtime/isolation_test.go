package runtime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"personal-relay/internal/desktop/bridge"
)

// This integration test never calls an external provider. All outbound streams
// are routed to an in-process TLS fixture through the host-side bridge.
func TestIsolationIntegration(t *testing.T) {
	if os.Getenv("RELAY_TEST_ISOLATION") != "1" {
		t.Skip("run scripts/test-isolation.sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var idbytes [6]byte
	if _, e := rand.Read(idbytes[:]); e != nil {
		t.Fatal(e)
	}
	id := "test-" + hex.EncodeToString(idbytes[:])
	project := t.TempDir()
	m, e := New(Config{ID: id, Project: project, Image: os.Getenv("RELAY_WORKER_IMAGE")})
	if e != nil {
		t.Fatal(e)
	}
	defer m.command(t.Context(), "volume", "rm", "-f", name(m.Config)+"-home").Run()
	defer m.command(t.Context(), "rm", "-f", name(m.Config)).Run()
	if IsPodman(m.Docker) {
		t.Setenv("RELAY_PODMAN_RELABEL", m.Config.Project)
	}
	if e = m.Create(ctx); e != nil {
		t.Fatal(e)
	}
	otherConfig := m.Config
	otherConfig.Project = t.TempDir()
	other, err := New(otherConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Inspect(ctx); err == nil || err.Error() != "unsafe worker mounts" {
		t.Fatalf("expected rejection for a different project, got %v", err)
	}
	if err := m.Inspect(ctx); err != nil {
		t.Fatalf("original project no longer accessible: %v", err)
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		e := m.Exec(ctx, nil, &out, &out, args...)
		return out.String(), e
	}
	if _, e = m.command(ctx, "exec", "-d", name(m.Config), "/usr/local/bin/xdg-open", "about:blank").CombinedOutput(); e != nil {
		t.Fatal(e)
	}
	browserReady := false
	for i := 0; i < 40; i++ {
		if _, e = run("pgrep", "-f", "chromium.*--incognito"); e == nil {
			if _, e = run("curl", "-fsS", "--noproxy", "*", "http://127.0.0.1:6080/vnc.html"); e == nil {
				browserReady = true
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !browserReady {
		t.Fatal("Chromium or noVNC did not start")
	}
	// The worker ships only the static noVNC client. Check its dependencies
	// over HTTP as well as the WebSocket handshake below.
	if out, err := run("python3", "-c", `from pathlib import Path
from urllib.request import build_opener, ProxyHandler
client = build_opener(ProxyHandler({}))
for path in ("app/ui.js", "app/styles/base.css", "core/rfb.js",
             "vendor/pako/lib/zlib/inflate.js", "defaults.json", "mandatory.json", "package.json"):
    with client.open("http://127.0.0.1:6080/" + path, timeout=3) as response:
        if not response.read(1):
            raise RuntimeError("empty noVNC resource: " + path)
if not Path("/usr/share/doc/novnc/copyright").is_file():
    raise RuntimeError("missing noVNC license")
`); err != nil {
		t.Fatalf("noVNC client: %v %s", err, out)
	}
	time.Sleep(2 * time.Second)
	// Report only the selected mode, never the browser arguments or environment.
	mode, err := run("python3", "-c", `from pathlib import Path
for proc in Path("/proc").glob("[0-9]*"):
    try:
        argv = (proc / "cmdline").read_bytes().split(b"\x00")
    except (FileNotFoundError, ProcessLookupError, PermissionError):
        continue
    if argv[0] != b"/usr/lib/chromium/chromium" or b"--incognito" not in argv:
        continue
    if any(arg.startswith(b"--type=") for arg in argv):
        continue
    if b"--proxy-server=http://127.0.0.1:3128" not in argv:
        raise SystemExit("missing browser proxy")
    print("compatibility" if b"--no-sandbox" in argv else "native requested")
    break
else:
    raise SystemExit("Chromium did not remain running")
`)
	if err != nil {
		t.Fatalf("browser mode check failed: %v", err)
	}
	t.Logf("Chromium sandbox mode: %s", strings.TrimSpace(mode))

	checkIsolation := func(stage string) {
		t.Helper()
		if out, e := run("python3", "-c", `import socket
for family,addr in [(socket.AF_INET,('1.1.1.1',443)),(socket.AF_INET6,('2606:4700:4700::1111',443))]:
 s=socket.socket(family);s.settimeout(1)
 try: s.connect(addr);raise RuntimeError('direct egress succeeded')
 except OSError: pass
 finally: s.close()
try: socket.getaddrinfo('example.com',443);raise RuntimeError('DNS succeeded')
except socket.gaierror: pass
`); e != nil {
			t.Fatalf("%s: direct network: %v %s", stage, e, out)
		}
	}
	checkIsolation("initial")
	var out string
	// A controlled local executable exercises only session flags and locking; no installer or provider.
	if out, e = run("sh", "-c", `mkdir -p /home/relay/.local/bin; printf '%s\n' '#!/bin/sh' 'printf "%s\n" "$*" > /home/relay/last-args' 'while [ ! -e /home/relay/stop ]; do sleep 0.1; done' > /home/relay/.local/bin/claude; chmod 700 /home/relay/.local/bin/claude`); e != nil {
		t.Fatalf("fixture setup: %v %s", e, out)
	}
	sessionID := "d33e23d3-93e0-4421-a4a6-931dfe170681"
	first := make(chan error, 1)
	go func() { first <- m.Launch(ctx, sessionID, "new", "subscription", false, nil, io.Discard, io.Discard) }()
	started := false
	for i := 0; i < 50; i++ {
		if out, e = run("cat", "/home/relay/last-args"); e == nil && strings.TrimSpace(out) == "--session-id "+sessionID {
			started = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !started {
		t.Fatal("first session did not start")
	}
	if e = m.Launch(ctx, sessionID, "resume", "subscription", false, nil, io.Discard, io.Discard); e == nil {
		t.Fatal("duplicate session started")
	}
	if _, e = run("touch", "/home/relay/stop"); e != nil {
		t.Fatal(e)
	}
	if e = <-first; e != nil {
		t.Fatal(e)
	}
	if e = m.Launch(ctx, sessionID, "resume", "subscription", false, nil, io.Discard, io.Discard); e != nil {
		t.Fatal(e)
	}
	if out, e = run("cat", "/home/relay/last-args"); e != nil || strings.TrimSpace(out) != "--resume "+sessionID {
		t.Fatalf("wrong resume arguments: %q %v", out, e)
	}
	startedPost := make(chan struct{})
	canceledPost := make(chan struct{})
	var posts atomic.Int32
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if posts.Add(1) != 1 {
				http.Error(w, "unexpected replay", 409)
				return
			}
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				return
			}
			close(startedPost)
			select {
			case <-r.Context().Done():
				close(canceledPost)
			case <-ctx.Done():
			}
			return
		}
		io.WriteString(w, "controlled fixture")
	}))
	defer func() {
		// Release a blocked fixture even when the test fails mid-request.
		cancel()
		fixture.Close()
	}()
	if resp, e := fixture.Client().Get(fixture.URL); e != nil {
		t.Fatal(e)
	} else {
		resp.Body.Close()
	}
	attach := func() (*bridge.Session, io.Closer) {
		t.Helper()
		rw, e := m.Attach(ctx)
		if e != nil {
			t.Fatal(e)
		}
		s, e := bridge.New(rw, true, func(ctx context.Context, r bridge.Request) (net.Conn, error) {
			if r.Kind != "connect" || r.Target != "fixture.test:443" {
				return nil, io.EOF
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", fixture.Listener.Addr().String())
		})
		if e != nil {
			rw.Close()
			t.Fatal(e)
		}
		return s, rw
	}
	s, _ := attach()
	defer s.Close()
	browser, err := s.Open(ctx, bridge.Request{Kind: "local", Target: "browser"})
	if err != nil {
		t.Fatal("browser bridge:", err)
	}
	_, err = fmt.Fprint(browser, "GET /websockify HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(browser), &http.Request{Method: "GET"})
	if err != nil || resp.StatusCode != 101 {
		t.Fatalf("noVNC websocket handshake: %v", err)
	}
	browser.Close()
	checkForwarding := func() {
		t.Helper()
		var out string
		var e error
		for i := 0; i < 30; i++ {
			out, e = run("curl", "-sk", "--noproxy", "", "-x", "http://127.0.0.1:3128", "--max-time", "2", "https://fixture.test/")
			if e == nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if e != nil || out != "controlled fixture" {
			t.Fatalf("forwarding failed: %v %q", e, out)
		}
	}
	checkForwarding()
	if out, e = run("sh", "-c", "printf preserved > /home/relay/state"); e != nil {
		t.Fatalf("write state: %v %s", e, out)
	}
	checkDisconnected := func(stage string) {
		t.Helper()
		checkIsolation(stage)
		if _, err := run("curl", "-sk", "--noproxy", "", "-x", "http://127.0.0.1:3128", "--max-time", "2", "https://fixture.test/"); err == nil {
			t.Fatalf("%s: forwarding still active", stage)
		}
	}
	// Drop the real worker while an acknowledged POST is waiting for a response.
	// Only the disposable test container's relay-worker process is targeted.
	postResult := make(chan error, 1)
	go func() {
		_, err := run("curl", "-sk", "--noproxy", "", "-x", "http://127.0.0.1:3128", "--max-time", "30", "--data", "fixture", "https://fixture.test/")
		postResult <- err
	}()
	select {
	case <-startedPost:
	case err := <-postResult:
		t.Fatalf("POST stopped before reaching fixture: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("POST did not reach fixture")
	}
	if _, err := run("pkill", "-KILL", "-x", "relay-worker"); err != nil {
		t.Fatal("stop test worker:", err)
	}
	deadline, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	for label, ch := range map[string]<-chan struct{}{"bridge": s.Done(), "POST": canceledPost} {
		select {
		case <-ch:
		case <-deadline.Done():
			t.Fatalf("%s remained open after crash", label)
		}
	}
	select {
	case err := <-postResult:
		if err == nil {
			t.Fatal("interrupted POST appeared successful")
		}
	case <-deadline.Done():
		t.Fatal("POST client did not exit")
	}
	checkDisconnected("worker crash")
	recovered, transport := attach()
	defer recovered.Close()
	checkForwarding()
	// Drop the host transport without asking the bridge to shut down.
	if err := transport.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-recovered.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("bridge survived host transport loss")
	}
	checkDisconnected("host transport loss")
	reconnected, _ := attach()
	defer reconnected.Close()
	checkForwarding()
	reconnected.Close()
	checkDisconnected("clean disconnect")
	if out, e = run("cat", "/home/relay/state"); e != nil || strings.TrimSpace(out) != "preserved" {
		t.Fatalf("lost state: %q %v", out, e)
	}
	if _, e = m.command(ctx, "restart", name(m.Config)).CombinedOutput(); e != nil {
		t.Fatal(e)
	}
	if out, e = run("cat", filepath.Join("/home/relay", "state")); e != nil || strings.TrimSpace(out) != "preserved" {
		t.Fatalf("lost state on restart: %q %v", out, e)
	}
	checkDisconnected("container restart")
	restarted, _ := attach()
	defer restarted.Close()
	checkForwarding()
	if posts.Load() != 1 {
		t.Fatal("interrupted POST replayed")
	}
	restarted.Close()
	if resp, e := fixture.Client().Get(fixture.URL); e != nil {
		t.Fatal("host networking affected:", e)
	} else {
		resp.Body.Close()
	}

	// Reuse the test volume with a stopped container so the extra mount
	// must be rejected before Create can start the worker.
	if err := m.command(ctx, "rm", "-f", name(m.Config)).Run(); err != nil {
		t.Fatal(err)
	}
	args, err := runArgs(m.Config)
	if err != nil {
		t.Fatal(err)
	}
	// Replace "run -d" with "create" and add a third test directory.
	args = append([]string{"create", "--mount", "type=bind,src=" + t.TempDir() + ",dst=/extra"}, args[2:]...)
	if out, err := m.command(ctx, m.workerArgs(args)...).CombinedOutput(); err != nil {
		t.Fatalf("create extra mount fixture: %v %s", err, out)
	}
	if err := m.Create(ctx); err == nil || err.Error() != "unsafe worker configuration" {
		t.Fatalf("expected refusal of extra mount, got %v", err)
	}
	state, err := m.command(ctx, "inspect", "--format", "{{.State.Status}}", name(m.Config)).Output()
	if err != nil || strings.TrimSpace(string(state)) != "created" {
		t.Fatalf("unexpected worker state: %q %v", state, err)
	}
}
