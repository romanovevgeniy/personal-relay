package remote

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestParseRecoveryStrict(t *testing.T) {
	token := strings.Repeat("a", 64)
	mode, tunnel, gateway, e := parseRecovery("MODE=both\nTUNNEL_TOKEN=" + token + "\nGATEWAY_TOKEN=" + token + "\n")
	if e != nil || mode != "both" || tunnel != token || gateway != token {
		t.Fatalf("%q %q %q %v", mode, tunnel, gateway, e)
	}
	for _, s := range []string{"MODE=both\nTUNNEL_TOKEN=" + token + "\n", "MODE=subscription\nTUNNEL_TOKEN=x\n", "MODE=subscription\nMODE=both\nTUNNEL_TOKEN=" + token + "\n", "MODE=subscription\nTUNNEL_TOKEN=" + token + "\nANTHROPIC_API_KEY=no\n", strings.Repeat("x", 3000)} {
		if _, _, _, e := parseRecovery(s); e == nil {
			t.Fatal("accepted invalid recovery")
		}
	}
}

func TestRecoveryOwnershipIntegration(t *testing.T) {
	if os.Getenv("RELAY_TEST_ISOLATION") != "1" {
		t.Skip("run scripts/test-isolation.sh")
	}
	token := strings.Repeat("a", 64)
	script := `set -eu
base=/opt/personal-relay-desktop
mkdir -m 700 -p "$base/fixture"
chmod 700 "$base"
printf '%s\n' personal-relay-desktop:fixture > "$base/fixture/owner"
printf 'MODE=subscription\nTUNNEL_TOKEN=%s\n' ` + shellQuote(token) + ` > "$base/fixture/env"
chmod 600 "$base/fixture/env"
run() { printf 'fixture\n' | sh -c ` + shellQuote(recoverScript) + `; }
run >/tmp/out
[ "$(wc -l </tmp/out)" -eq 2 ]
chmod 755 "$base/fixture"
if run >/tmp/out; then exit 1; fi
chmod 700 "$base/fixture"
chown 1234 "$base/fixture"
if run >/tmp/out; then exit 1; fi
chown 0 "$base/fixture"
mv "$base/fixture/env" "$base/fixture/real"
ln -s real "$base/fixture/env"
if run >/tmp/out; then exit 1; fi
rm "$base/fixture/env"
mv "$base/fixture/real" "$base/fixture/env"
chmod 644 "$base/fixture/env"
if run >/tmp/out; then exit 1; fi
`
	cmd := exec.Command("docker", "run", "--rm", "-i", "--network", "none", "--entrypoint", "sh", "python:3-alpine", "-s")
	cmd.Stdin = strings.NewReader(script)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("ownership checks failed: %v %s", e, out)
	}
}

func TestLogSummariesExcludePrivateFields(t *testing.T) {
	lines := logSummaries(`{"time":"2026-01-01T00:00:00Z","msg":"request","status":401,"route":"private","duration_ms":42}
{"time":"2026-01-01T00:00:00Z","msg":"private"}
private`)
	if len(lines) != 1 || lines[0] != "2026-01-01T00:00:00Z request HTTP 401 (42 ms)" {
		t.Fatal("unsafe or missing summary")
	}
}
