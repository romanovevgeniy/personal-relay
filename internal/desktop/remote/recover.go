package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
)

// Inputs are read from stdin; env is parsed as data and never evaluated.
const recoverScript = `set -eu
read -r id
base=/opt/personal-relay-desktop
dir="$base/$id"
[ ! -L "$base" ] && [ -d "$base" ] && [ "$(stat -c %u "$base")" = 0 ] && [ "$(stat -c %a "$base")" = 700 ] || exit 1
[ ! -L "$dir" ] && [ -d "$dir" ] && [ "$(stat -c %u "$dir")" = 0 ] && [ "$(stat -c %a "$dir")" = 700 ] || exit 1
[ ! -L "$dir/owner" ] && [ -f "$dir/owner" ] && [ "$(stat -c %u "$dir/owner")" = 0 ] && [ "$(cat "$dir/owner")" = "personal-relay-desktop:$id" ] || exit 1
[ ! -L "$dir/env" ] && [ -f "$dir/env" ] && [ "$(stat -c %u "$dir/env")" = 0 ] && [ "$(stat -c %a "$dir/env")" = 600 ] && [ "$(stat -c %s "$dir/env")" -le 65536 ] || exit 1
awk '/^(MODE|TUNNEL_TOKEN|GATEWAY_TOKEN)=/ { print }' "$dir/env"
`

func parseRecovery(s string) (string, string, string, error) {
	if len(s) > 2048 {
		return "", "", "", errors.New("invalid recovery data")
	}
	v := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		k, val, ok := strings.Cut(line, "=")
		if !ok || (k != "MODE" && k != "TUNNEL_TOKEN" && k != "GATEWAY_TOKEN") {
			return "", "", "", errors.New("invalid recovery data")
		}
		if _, ok = v[k]; ok {
			return "", "", "", errors.New("invalid recovery data")
		}
		v[k] = val
	}
	if (v["MODE"] != "both" && v["MODE"] != "subscription") || !validToken(v["TUNNEL_TOKEN"]) || (v["MODE"] == "both" && !validToken(v["GATEWAY_TOKEN"])) || (v["MODE"] == "subscription" && v["GATEWAY_TOKEN"] != "") {
		return "", "", "", errors.New("invalid recovery data")
	}
	return v["MODE"], v["TUNNEL_TOKEN"], v["GATEWAY_TOKEN"], nil
}

type boundedOutput struct{ bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 2048 {
		return 0, errors.New("output limit exceeded")
	}
	return b.Buffer.Write(p)
}

// RecoverTokens obtains only relay tokens from an existing root-owned deployment.
func (c *Client) RecoverTokens(ctx context.Context, id string) (mode, tunnel, gateway string, err error) {
	raw, e := c.readDeployment(ctx, id, recoverScript)
	if e != nil {
		return "", "", "", e
	}
	return parseRecovery(raw)
}

func (c *Client) readDeployment(ctx context.Context, id, script string) (string, error) {
	d := Deployment{ID: id, Mode: "subscription"}
	if !validDeployment(d) || strings.ContainsAny(c.sudoPassword, "\r\n\x00") {
		return "", errors.New("invalid recovery request")
	}
	probe, e := c.newSession(ctx)
	if e != nil {
		return "", errors.New("SSH unavailable")
	}
	stop := context.AfterFunc(ctx, func() { probe.Close() })
	e = probe.Run("test \"$(id -u)\" = 0 || sudo -n true")
	stop()
	probe.Close()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	cmd := "if [ \"$(id -u)\" -eq 0 ]; then exec sh -c " + shellQuote(script) + "; else exec sudo -n sh -c " + shellQuote(script) + "; fi"
	prefix := ""
	if e != nil {
		if c.sudoPassword == "" {
			return "", errors.New("sudo password required")
		}
		cmd = "exec sudo -S -p '' sh -c " + shellQuote(script)
		prefix = c.sudoPassword + "\n"
	}
	session, e := c.newSession(ctx)
	if e != nil {
		return "", errors.New("SSH unavailable")
	}
	defer session.Close()
	session.Stdin = strings.NewReader(prefix + id + "\n")
	var output boundedOutput
	session.Stdout = &output
	session.Stderr = io.Discard
	stop = context.AfterFunc(ctx, func() { session.Close() })
	e = session.Run(cmd)
	stop()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if e != nil {
		return "", errors.New("deployment recovery failed")
	}
	return output.String(), nil
}
