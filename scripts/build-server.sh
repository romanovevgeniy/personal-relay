#!/usr/bin/env bash
# Build the server only. Never load deployment credentials or start services.
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

usage() {
  cat <<'HELP'
Usage: bash scripts/build-server.sh [--docker]
  No arguments   Build dist/relay with Go 1.27.5+ (no Docker required).
  --docker       Build personal-relay:source with Docker (no host Go required).
HELP
}

if (( $# > 1 )); then usage >&2; exit 2; fi
case "${1-}" in
  '')
    command -v go >/dev/null || { echo 'Go 1.27.5+ required. Alternatively use --docker.' >&2; exit 1; }
    mkdir -p dist
    CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags='-s -w' -o dist/relay ./cmd/relay
    printf 'Built %s/dist/relay\n' "$PWD"
    ;;
  --docker)
    docker build --tag personal-relay:source .
    echo 'Built personal-relay:source'
    ;;
  --help|-h) usage ;;
  *) usage >&2; exit 2 ;;
esac
