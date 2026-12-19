package remote

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// provisionScript is fixed code. The only variable input, including credentials,
// travels on stdin; neither SSH commands nor process arguments contain secrets.
const provisionScript = `set -eu
umask 077
exec 3>&1
exec 1>&2
read -r id
read -r apiport
read -r tunnelport
read -r mode
expected=
case "$mode" in
 update:*) expected=${mode##*:}; mode=${mode#update:}; mode=${mode%%:*} ;;
esac
read -r env64
read -r archive64
. /etc/os-release
[ "$ID" = ubuntu ] && [ "$VERSION_ID" = 24.04 ] || exit 20

base=/opt/personal-relay-desktop
[ ! -L "$base" ] || exit 21
if [ ! -e "$base" ]; then mkdir -m 700 "$base" 2>/dev/null || true; fi
[ -d "$base" ] && [ ! -L "$base" ] && [ "$(stat -c %u "$base")" = 0 ] && [ "$(stat -c %a "$base")" = 700 ] || exit 21
# Serialize the complete transaction, including external SSH health checks.
[ ! -L "$base/.lock-$id" ] || exit 21
exec 9>"$base/.lock-$id"
flock -x 9
# apt and Docker installation are global host operations, even for distinct IDs.
[ ! -L "$base/.bootstrap.lock" ] || exit 21
exec 8>"$base/.bootstrap.lock"
flock -x 8
if [ -n "$expected" ]; then
 command -v docker >/dev/null || exit 21
elif ! command -v docker >/dev/null 2>&1; then
  apt-get update -qq
  apt-get install -y -qq ca-certificates curl
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  arch=$(dpkg --print-architecture)
  printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu noble stable\n' "$arch" > /etc/apt/sources.list.d/docker.list
  apt-get update -qq
  apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin
fi
flock -u 8
exec 8>&-
dir="$base/$id"
[ ! -L "$dir" ] || exit 21
if [ -e "$dir" ]; then
 [ -d "$dir" ] && [ "$(stat -c %u "$dir")" = 0 ] && [ -f "$dir/owner" ] && [ ! -L "$dir/owner" ] && [ "$(cat "$dir/owner")" = "personal-relay-desktop:$id" ] || exit 21
else
 [ -z "$expected" ] || exit 21
 mkdir -m 700 "$dir"
 printf '%s\n' "personal-relay-desktop:$id" > "$dir/owner"
fi
stage=$(mktemp -d "$dir/.build.XXXXXXXX")
rollback=
created=
cleanup() {
 status=$?
 if [ "$status" -ne 0 ] && [ -n "$created" ]; then docker rm -f "$created" >/dev/null 2>&1 || true; fi
 if [ "$status" -ne 0 ] && [ -n "$rollback" ]; then docker rename "$rollback" "$name" >/dev/null 2>&1 && docker start "$name" >/dev/null 2>&1 || true; fi
 rm -rf "$stage"
}
trap cleanup EXIT
trap 'exit 27' HUP INT TERM PIPE
printf '%s' "$env64" | base64 -d > "$stage/env"
if [ -n "$expected" ]; then
 [ "$(stat -c %a "$dir")" = 700 ] && [ ! -L "$dir/env" ] && [ -f "$dir/env" ] && [ "$(stat -c %u:%a "$dir/env")" = 0:600 ] || exit 22
 # Compare non-key settings under the deployment lock. Never export the API key.
 awk '!/^ANTHROPIC_API_KEY=/' "$dir/env" > "$stage/current"
 cmp -s "$stage/env" "$stage/current" || exit 22
 if [ "$mode" = both ]; then grep -q '^ANTHROPIC_API_KEY=.' "$dir/env" || exit 22; fi
elif [ -e "$dir/env" ]; then
 [ -f "$dir/env" ] && [ ! -L "$dir/env" ] && cmp -s "$stage/env" "$dir/env" || exit 22
else
 cp "$stage/env" "$dir/env"
 chmod 600 "$dir/env"
fi
mkdir "$stage/src"
printf '%s' "$archive64" | base64 -d | tar -xz -C "$stage/src" --no-same-owner --no-same-permissions
name="relay-desktop-$id"
old=$(docker ps -aq --filter "name=^/$name$")
if [ -n "$old" ]; then
 [ "$(docker inspect -f '{{ index .Config.Labels "personal-relay.owner" }}' "$old")" = "$id" ] || exit 23
fi
` + inspectRelease + `
if [ -n "$expected" ]; then
 [ -n "$old" ] || exit 23
 current=$(release "$old") || exit 23
 [ "$current" = "$expected" ] || exit 23
 [ "$(docker port "$old" 8081/tcp)" = "127.0.0.1:$tunnelport" ] || exit 24
 if [ "$mode" = both ]; then
  [ "$(docker port "$old" 8080/tcp)" = "127.0.0.1:$apiport" ] || exit 24
 fi
fi
otherports=$(docker ps --format '{{.Names}} {{.Ports}}' | awk -v own="$name" '$1 != own {print}')
for port in "$tunnelport" $( [ "$mode" = subscription ] || printf '%s' "$apiport" ); do
 if printf '%s\n' "$otherports" | grep -Eq "(^|[^0-9]):$port->"; then exit 24; fi
 if ss -H -ltn "sport = :$port" | grep -q .; then
  [ -n "$old" ] && docker port "$old" | grep -Fq "127.0.0.1:$port" || exit 24
 fi
done
docker build -t "$name" "$stage/src"
if [ -n "$old" ]; then
 previous="$name-rollback-$$"
 docker stop "$old" >/dev/null
 if ! docker rename "$old" "$previous"; then docker start "$old" >/dev/null 2>&1 || true; exit 26; fi
 rollback="$previous"
fi
set -- -p "127.0.0.1:$tunnelport:8081"
if [ "$mode" = both ]; then set -- "$@" -p "127.0.0.1:$apiport:8080"; fi
# Record the candidate ID before starting it so a failed start can be undone.
created=$(docker create --name "$name" --label "personal-relay.owner=$id" --label "personal-relay.version=` + ServerVersion + `" --restart unless-stopped --env-file "$dir/env" "$@" "$name")
docker start "$created" >/dev/null
healthy=
for i in $(seq 1 60); do
 if docker exec "$name" relay healthcheck >/dev/null 2>&1 && docker exec "$name" wget -q -O /dev/null http://127.0.0.1:8081/healthz; then healthy=1; break; fi
 sleep 1
done
[ -n "$healthy" ] || exit 25
printf 'RELAY_READY\n' >&3
decision=$(timeout 90 sh -c 'read -r answer && printf "%s" "$answer"') || exit 27
[ "$decision" = commit ] || exit 27
# After commit, cleanup failures must never remove the verified replacement.
created=
if [ -n "$rollback" ]; then docker rm -f "$rollback" >/dev/null || true; fi
`

func validateBundle(b []byte) error {
	if len(b) == 0 || len(b) > 64<<20 {
		return errors.New("invalid server bundle")
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return errors.New("invalid server bundle")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	found := false
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return errors.New("invalid server bundle")
		}
		name := path.Clean(h.Name)
		if name == "." && h.Typeflag == tar.TypeDir {
			continue
		}
		if strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") || h.Size < 0 || (h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA && h.Typeflag != tar.TypeDir) {
			return errors.New("unsafe server bundle")
		}
		total += h.Size
		if total > 256<<20 {
			return errors.New("server bundle too large")
		}
		if name == "Dockerfile" && h.Typeflag != tar.TypeDir {
			found = true
		}
	}
	if !found {
		return errors.New("server bundle missing Dockerfile")
	}
	return nil
}
func validToken(s string) bool {
	if len(s) < 64 || len(s) > 256 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func (c *Client) Provision(ctx context.Context, d Deployment, bundle []byte, progress func(string)) (Info, error) {
	return c.deploy(ctx, d, bundle, progress, "")
}

func (c *Client) Update(ctx context.Context, d Deployment, bundle []byte, expected string) (Info, error) {
	if !CanUpdate(expected) || d.TunnelPort == 0 || (d.Mode != "subscription" && d.APIPort == 0) {
		return Info{}, errors.New("invalid server update")
	}
	d.APIKey = ""
	return c.deploy(ctx, d, bundle, nil, expected)
}

func (c *Client) deploy(ctx context.Context, d Deployment, bundle []byte, progress func(string), expected string) (Info, error) {
	if !validDeployment(d) {
		return Info{}, errors.New("invalid deployment")
	}
	if d.APIPort == 0 {
		d.APIPort = 28080
	}
	if d.TunnelPort == 0 {
		d.TunnelPort = 28081
	}
	if d.APIPort == d.TunnelPort {
		return Info{}, errors.New("invalid deployment ports")
	}
	if !validToken(d.TunnelToken) || (d.Mode != "subscription" && (!validToken(d.GatewayToken) || (expected == "" && len(d.APIKey) == 0) || strings.ContainsAny(d.APIKey, "\r\n\x00") || strings.TrimSpace(d.APIKey) != d.APIKey)) {
		return Info{}, errors.New("invalid deployment credentials")
	}
	if err := validateBundle(bundle); err != nil {
		return Info{}, err
	}
	if c.ssh == nil {
		return Info{}, errors.New("SSH unavailable")
	}
	if strings.ContainsAny(c.sudoPassword, "\r\n\x00") {
		return Info{}, errors.New("invalid sudo credential")
	}
	if progress != nil {
		progress("Подготовка сервера")
	}
	// Determine whether sudo requires a password before streaming privileged input.
	probe, err := c.newSession(ctx)
	if err != nil {
		return Info{}, errors.New("SSH session unavailable")
	}
	stop := context.AfterFunc(ctx, func() { probe.Close() })
	err = probe.Run("test \"$(id -u)\" = 0 || sudo -n true")
	stop()
	probe.Close()
	if ctx.Err() != nil {
		return Info{}, ctx.Err()
	}
	cmd := "if [ \"$(id -u)\" -eq 0 ]; then exec sh -c " + shellQuote(provisionScript) + "; else exec sudo -n sh -c " + shellQuote(provisionScript) + "; fi"
	prefix := ""
	if err != nil {
		if c.sudoPassword == "" {
			return Info{}, errors.New("sudo password required")
		}
		cmd = "exec sudo -S -p '' sh -c " + shellQuote(provisionScript)
		prefix = c.sudoPassword + "\n"
	}
	mode := d.Mode
	if mode == "api" {
		mode = "both"
	}
	env := fmt.Sprintf("MODE=%s\nRELAY_DEPLOYMENT=container\nTUNNEL_POLICY=public-https\nTUNNEL_TOKEN=%s\n", mode, d.TunnelToken)
	if mode == "both" {
		if expected == "" {
			env += fmt.Sprintf("ANTHROPIC_API_KEY=%s\n", d.APIKey)
		}
		env += fmt.Sprintf("GATEWAY_TOKEN=%s\n", d.GatewayToken)
	}
	action := mode
	if expected != "" {
		action = "update:" + mode + ":" + expected
	}
	input := fmt.Sprintf("%s%s\n%d\n%d\n%s\n%s\n%s\n", prefix, d.ID, d.APIPort, d.TunnelPort, action, base64.StdEncoding.EncodeToString([]byte(env)), base64.StdEncoding.EncodeToString(bundle))
	session, err := c.newSession(ctx)
	if err != nil {
		return Info{}, errors.New("SSH session unavailable")
	}
	defer session.Close()
	inputRead, inputWrite := io.Pipe()
	defer inputRead.Close()
	defer inputWrite.Close()
	session.Stdin = inputRead
	stdout, err := session.StdoutPipe()
	if err != nil {
		return Info{}, errors.New("SSH session unavailable")
	}
	session.Stderr = io.Discard
	stop = context.AfterFunc(ctx, func() { inputWrite.Close(); session.Close() })
	defer stop()
	if err = session.Start(cmd); err != nil {
		if ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		return Info{}, errors.New("server provisioning failed")
	}
	written := make(chan error, 1)
	go func() { _, err := io.WriteString(inputWrite, input); written <- err }()
	line, readErr := bufio.NewReader(io.LimitReader(stdout, 64)).ReadString('\n')
	if readErr != nil || line != "RELAY_READY\n" {
		inputWrite.Close()
		_ = session.Wait()
		if ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		return Info{}, errors.New("server provisioning failed; check operating system, ownership, ports and Docker")
	}
	if err = <-written; err != nil {
		inputWrite.Close()
		_ = session.Wait()
		return Info{}, errors.New("server provisioning failed")
	}
	info := Info{TunnelPort: d.TunnelPort, Version: ServerVersion}
	if mode == "both" {
		info.APIPort = d.APIPort
	}
	if progress != nil {
		progress("Проверка сервера")
	}
	verifyErr := c.Verify(ctx, info)
	decision := "commit\n"
	if verifyErr != nil {
		decision = "abort\n"
	}
	_, writeErr := io.WriteString(inputWrite, decision)
	inputWrite.Close()
	waitErr := session.Wait()
	if verifyErr != nil {
		return Info{}, verifyErr
	}
	if ctx.Err() != nil {
		return Info{}, ctx.Err()
	}
	if writeErr != nil || waitErr != nil {
		return Info{}, errors.New("server provisioning failed")
	}
	return info, nil
}
