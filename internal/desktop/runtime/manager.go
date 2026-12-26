// Package runtime operates isolated Docker workers. Docker must be trusted and local.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"

	"personal-relay/internal/desktop/profile"
)

type Config struct {
	ID, Project, Image string
	UID, GID           int
}

func (c *Config) normalize() error {
	if !profile.ValidID(c.ID) || c.Image == "" || strings.HasPrefix(c.Image, "-") {
		return errors.New("invalid worker settings")
	}
	p, e := filepath.EvalSymlinks(c.Project)
	if e != nil {
		return errors.New("project unavailable")
	}
	p, e = filepath.Abs(p)
	if e != nil || strings.ContainsAny(p, ",\n\r") {
		return errors.New("invalid project path")
	}
	st, e := os.Stat(p)
	if e != nil || !st.IsDir() {
		return errors.New("project must be a directory")
	}
	c.Project = p
	uid, gid := projectOwner(st)
	if uid <= 0 || gid <= 0 {
		return errors.New("project owner must be unprivileged")
	}
	c.UID, c.GID = uid, gid
	return nil
}
func name(c Config) string { return "relay-desktop-" + c.ID }
func runArgs(c Config) ([]string, error) {
	if !profile.ValidID(c.ID) || !filepath.IsAbs(c.Project) || strings.ContainsAny(c.Project, ",\n\r") || c.UID <= 0 || c.GID <= 0 || c.Image == "" || strings.HasPrefix(c.Image, "-") {
		return nil, errors.New("invalid worker settings")
	}
	return []string{"run", "-d", "--name", name(c), "--label", "personal-relay.profile=" + c.ID, "--network", "none", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", fmt.Sprintf("%d:%d", c.UID, c.GID), "--tmpfs", "/tmp:rw,nosuid,nodev,size=256m", "--mount", "type=volume,src=" + name(c) + "-home,dst=/home/relay", "--mount", "type=bind,src=" + c.Project + ",dst=/workspace", "--workdir", "/workspace", c.Image}, nil
}

type inspect struct {
	EffectiveCaps, BoundingCaps json.RawMessage
	Config                      inspectConfig
	HostConfig                  hostConfig
	Mounts                      []mount
	State                       struct{ Running bool }
	NetworkSettings             struct{ Ports map[string]json.RawMessage }
}

// Podman 4 serializes the entrypoint as one string. Never split shell words:
// the same exact single-path check applies to both representations.
type workerEntrypoint []string

func (entry *workerEntrypoint) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var path string
		if err := json.Unmarshal(b, &path); err != nil {
			return err
		}
		*entry = workerEntrypoint{path}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(entry))
}

type inspectConfig struct {
	Image, User, WorkingDir string
	Entrypoint              workerEntrypoint
	Cmd, Env                []string
	Labels                  map[string]string
}
type hostConfig struct {
	NetworkMode                                string
	CapDrop, CapAdd, SecurityOpt               []string
	Privileged                                 bool
	PidMode, IpcMode                           string
	Devices, DeviceRequests, DeviceCgroupRules []json.RawMessage
	VolumesFrom                                []string
	Tmpfs                                      map[string]string
	UTSMode, UsernsMode                        string
	PortBindings                               map[string]json.RawMessage
	Binds                                      []string
}
type mount struct {
	Type, Name, Source, Destination string
	RW                              bool
}

func safeEnv(env []string) bool {
	required := map[string]string{"HOME": "/home/relay", "DISPLAY": ":99", "HTTPS_PROXY": "http://127.0.0.1:3128", "HTTP_PROXY": "http://127.0.0.1:3128", "NO_PROXY": "127.0.0.1,localhost", "PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	seen := map[string]bool{}
	for _, item := range env {
		k, v, ok := strings.Cut(item, "=")
		expected, allowed := required[k]
		if !ok || !allowed || seen[k] || expected != v {
			return false
		}
		seen[k] = true
	}
	return len(seen) == len(required)
}
func validateInspect(b []byte, c Config) error { return validateEngineInspect(b, c, false) }
func validateEngineInspect(b []byte, c Config, podman bool) error {
	var items []inspect
	if json.Unmarshal(b, &items) != nil || len(items) != 1 {
		return errors.New("invalid worker inspect")
	}
	x := items[0]
	if podman {
		if err := normalizePodman(&x, c); err != nil {
			return err
		}
	}
	h := x.HostConfig
	has := func(xs []string, s string) bool {
		for _, v := range xs {
			if v == s {
				return true
			}
		}
		return false
	}
	if x.Config.Image != c.Image || x.Config.User != fmt.Sprintf("%d:%d", c.UID, c.GID) || x.Config.Labels["personal-relay.profile"] != c.ID || x.Config.WorkingDir != "/workspace" || len(x.Config.Entrypoint) != 1 || x.Config.Entrypoint[0] != "/usr/local/bin/start.sh" || len(x.Config.Cmd) != 0 || !safeEnv(x.Config.Env) || h.NetworkMode != "none" || !has(h.CapDrop, "ALL") || !has(h.SecurityOpt, "no-new-privileges") || len(h.SecurityOpt) != 1 || len(h.CapAdd) > 0 || h.Privileged || h.PidMode != "" || (h.IpcMode != "" && h.IpcMode != "private") || len(h.Devices) > 0 || len(h.DeviceRequests) > 0 || len(h.DeviceCgroupRules) > 0 || len(h.VolumesFrom) > 0 || len(h.Tmpfs) != 1 || h.Tmpfs["/tmp"] != "rw,nosuid,nodev,size=256m" || h.UTSMode == "host" || h.UsernsMode == "host" || len(h.PortBindings) > 0 || len(x.NetworkSettings.Ports) > 0 || len(x.Mounts) != 2 {
		return errors.New("unsafe worker configuration")
	}
	foundHome, foundProject := false, false
	for _, m := range x.Mounts {
		if m.Type == "volume" && m.Name == name(c)+"-home" && m.Destination == "/home/relay" && m.RW {
			foundHome = true
		}
		if m.Type == "bind" && m.Destination == "/workspace" && m.RW && matchesProject(m.Source, c.Project) {
			foundProject = true
		}
	}
	if !foundHome || !foundProject {
		return errors.New("unsafe worker mounts")
	}
	return nil
}

type Manager struct {
	Config Config
	Docker string
	mu     sync.Mutex
}

func New(c Config) (*Manager, error) {
	if e := c.normalize(); e != nil {
		return nil, e
	}
	docker, e := ResolveDocker()
	if e != nil {
		if os.Getenv("RELAY_ENGINE") != "" {
			return nil, e
		}
		docker = "docker"
	}
	return &Manager{Config: c, Docker: docker}, nil
}
func (m *Manager) command(ctx context.Context, args ...string) *exec.Cmd {
	return DockerCommand(ctx, m.Docker, args...)
}
func (m *Manager) run(ctx context.Context, args ...string) ([]byte, error) {
	out, e := m.command(ctx, args...).Output()
	if e != nil {
		if IsPodman(m.Docker) {
			return nil, errors.New("Podman operation failed")
		}
		return nil, errors.New("Docker operation failed")
	}
	return out, nil
}
func (m *Manager) inspectContainer(ctx context.Context) ([]byte, error) {
	if IsPodman(m.Docker) {
		return m.run(ctx, "container", "inspect", name(m.Config))
	}
	return m.run(ctx, "inspect", name(m.Config))
}
func (m *Manager) Inspect(ctx context.Context) error {
	b, e := m.inspectContainer(ctx)
	if e != nil {
		return e
	}
	if err := validateEngineInspect(b, m.Config, IsPodman(m.Docker)); err != nil {
		return err
	}
	var items []inspect
	if json.Unmarshal(b, &items) != nil || len(items) != 1 || !items[0].State.Running {
		return errors.New("worker is not running")
	}
	return nil
}

var containerID = regexp.MustCompile(`^[a-f0-9]{64}$`)

var ErrProjectAccess = errors.New("Podman cannot access the project directory")

func (m *Manager) checkStarted(ctx context.Context) error {
	if err := m.Inspect(ctx); err != nil {
		return err
	}
	if IsPodman(m.Docker) {
		// Reading the directory also checks SELinux permissions without modifying the checkout.
		if err := m.command(ctx, "exec", name(m.Config), "/bin/sh", "-c", "test -w /workspace && ls -A /workspace >/dev/null").Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrProjectAccess
		}
	}
	return nil
}

func (m *Manager) Create(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, e := m.inspectContainer(ctx); e == nil {
		if e = validateEngineInspect(b, m.Config, IsPodman(m.Docker)); e != nil {
			return e
		}
		_, e = m.run(ctx, "start", name(m.Config))
		if e != nil || !IsPodman(m.Docker) {
			return e
		}
		return m.checkStarted(ctx)
	}
	c := m.Config
	volumeArgs := []string{"volume", "create"}
	if IsPodman(m.Docker) {
		volumeArgs = append(volumeArgs, "--ignore")
	}
	if _, e := m.run(ctx, append(volumeArgs, name(c)+"-home")...); e != nil {
		return e
	}
	initArgs := []string{"run", "--rm", "--network", "none", "--cap-drop", "ALL", "--cap-add", "CHOWN", "--security-opt", "no-new-privileges", "--user", "0:0", "--entrypoint", "/bin/chown", "--mount", "type=volume,src=" + name(c) + "-home,dst=/home/relay", c.Image, fmt.Sprintf("%d:%d", c.UID, c.GID), "/home/relay"}
	if IsPodman(m.Docker) {
		initArgs = append([]string{"run", "--userns", "keep-id", "--pull=never", "--http-proxy=false"}, initArgs[1:]...)
	}
	_, e := m.run(ctx, initArgs...)
	if e != nil {
		return e
	}
	a, e := runArgs(c)
	if e != nil {
		return e
	}
	a = m.workerArgs(a)
	created, err := m.run(ctx, a...)
	if err != nil {
		return err
	}
	err = m.checkStarted(ctx)
	// Only discard this new, inaccessible Podman container. Its named home
	// volume survives, and a retry can apply the requested SELinux mount label.
	if IsPodman(m.Docker) && errors.Is(err, ErrProjectAccess) {
		id := strings.TrimSpace(string(created))
		if !containerID.MatchString(id) {
			return fmt.Errorf("%w: invalid new container ID", err)
		}
		if _, cleanupErr := m.run(ctx, "rm", "-t", "0", "-f", id); cleanupErr != nil {
			return fmt.Errorf("%w: failed to discard new container", err)
		}
	}
	return err
}

func (m *Manager) workerArgs(a []string) []string {
	c := m.Config
	if IsPodman(m.Docker) {
		// Only relabel an explicitly named, dedicated checkout.
		if target := os.Getenv("RELAY_PODMAN_RELABEL"); target != "" && target == c.Project {
			for i, arg := range a {
				if arg == "type=bind,src="+c.Project+",dst=/workspace" {
					a[i] += ",relabel=private"
				}
			}
		}
		a = append([]string{a[0], "--userns", "keep-id", "--ipc", "private", "--hostname", "relay", "--http-proxy=false", "--pull=never"}, a[1:]...)
	}
	return a
}

type process struct {
	in   io.WriteCloser
	out  io.ReadCloser
	cmd  *exec.Cmd
	once sync.Once
}

func (p *process) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *process) Write(b []byte) (int, error) { return p.in.Write(b) }
func (p *process) Close() error {
	p.once.Do(func() {
		p.in.Close()
		p.out.Close()
		if p.cmd.Process != nil {
			p.cmd.Process.Kill()
		}
		p.cmd.Wait()
	})
	return nil
}
func (m *Manager) Attach(ctx context.Context) (io.ReadWriteCloser, error) {
	if e := m.Inspect(ctx); e != nil {
		return nil, e
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	cmd := DockerCommand(context.Background(), m.Docker, "exec", "-i", name(m.Config), "/usr/local/bin/relay-worker")
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		return nil, e
	}
	cmd.Stderr = io.Discard
	if e = cmd.Start(); e != nil {
		in.Close()
		out.Close()
		return nil, errors.New("worker attach failed")
	}
	return &process{in: in, out: out, cmd: cmd}, nil
}
func (m *Manager) Exec(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	if e := m.Inspect(ctx); e != nil {
		return e
	}
	a := append([]string{"exec", "-i", name(m.Config)}, args...)
	cmd := m.command(ctx, a...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if e := cmd.Run(); e != nil {
		return errors.New("worker command failed")
	}
	return nil
}
func (m *Manager) Build(ctx context.Context, buildContext string) error {
	_, e := m.run(ctx, "build", "-t", m.Config.Image, "-f", filepath.Join(buildContext, "deploy/worker/Dockerfile"), buildContext)
	return e
}
func NativeUID() (int, int) {
	if goruntime.GOOS == "linux" {
		return os.Getuid(), os.Getgid()
	}
	return 1000, 1000
}
func UserString(uid, gid int) string { return strconv.Itoa(uid) + ":" + strconv.Itoa(gid) }

var sessionPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Launch executes one interactive Claude process; flock in the worker prevents duplicates.
func ValidSessionID(id string) bool { return sessionPattern.MatchString(id) }

func (m *Manager) Launch(ctx context.Context, session, action, mode string, tty bool, in io.Reader, out, errout io.Writer) error {
	if !sessionPattern.MatchString(session) || (action != "new" && action != "resume") || (mode != "api" && mode != "both" && mode != "subscription") {
		return errors.New("invalid launch request")
	}
	if err := m.Inspect(ctx); err != nil {
		return err
	}
	flags := "-i"
	if tty {
		flags = "-it"
	}
	cmd := m.command(ctx, "exec", flags, name(m.Config), "/usr/local/bin/launch.sh", session, action, mode)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errout
	if err := cmd.Run(); err != nil {
		return errors.New("Claude process stopped or session already active")
	}
	return nil
}

// AllowedLaunchMode validates the explicit UI choice against provisioned mode.
func AllowedLaunchMode(profileMode, choice string) bool {
	return (choice == "api" || choice == "subscription") && (profileMode == "both" || profileMode == choice)
}
