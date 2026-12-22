#!/usr/bin/env bash
# Linux only. Run separately from bridge tests (loopback ports 3128 and 3129).
# Verbose mode retains subtest output and distorts the process RSS samples.
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
if [[ $(go env GOOS) != linux || ! -r /proc/self/status ]]; then
  echo "The soak test requires Linux with procfs." >&2
  exit 1
fi
work=$(mktemp -d)
trap 'rm -f "$work/remote.test"; rmdir "$work"' EXIT
go test -c -o "$work/remote.test" ./internal/desktop/remote
RELAY_SOAK_MINUTES="${RELAY_SOAK_MINUTES:-60}" "$work/remote.test" \
  -test.parallel=4 -test.timeout=70m -test.run '^TestDesktopSoak$'
