package remote

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Bump with each server release. This is independent of the worker protocol.
const ServerVersion = "0.1.0"
const Legacy = "legacy"

func release(s string) ([3]int, bool) {
	var v [3]int
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, part := range parts {
		n, e := strconv.ParseUint(part, 10, 31)
		if e != nil || strconv.FormatUint(n, 10) != part {
			return v, false
		}
		v[i] = int(n)
	}
	return v, true
}

func CanUpdate(current string) bool {
	if current == Legacy {
		return true
	}
	a, ok := release(current)
	b, valid := release(ServerVersion)
	if !ok || !valid {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// Only an absent label on a running, owned container denotes a legacy release.
const inspectRelease = `
release() {
 [ "$(docker inspect -f '{{ index .Config.Labels "personal-relay.owner" }}' "$1")" = "$id" ] || return 1
 [ "$(docker inspect -f '{{.State.Running}}' "$1")" = true ] || return 1
 version=$(docker inspect -f '{{ index .Config.Labels "personal-relay.version" }}' "$1") || return 1
 printf '%s\n' "${version:-legacy}"
}
`

func (c *Client) ServerRelease(ctx context.Context, id string) (string, error) {
	s, e := c.readDeployment(ctx, id, "set -eu\nread -r id\n"+inspectRelease+`release "relay-desktop-$id"`)
	v := strings.TrimSuffix(s, "\n")
	if _, ok := release(v); e != nil || (!ok && v != Legacy) {
		return "", errors.New("server version unavailable")
	}
	return v, nil
}
