#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
mkdir -p "$ROOT/dist"
# Enumerate server-only inputs: embedding desktop assets here would recursively
# embed this archive into itself during subsequent desktop builds.
tar -czf "$ROOT/dist/personal-relay.tar.gz" -C "$ROOT" \
  Dockerfile .dockerignore .env.example go.mod go.sum \
  cmd/relay internal/config internal/gateway internal/tunnel \
  deploy/Caddyfile deploy/compose.yaml deploy/compose.api.yaml deploy/compose.subscription.yaml deploy/compose.local.yaml install.sh README.md \
  scripts/check-deploy.sh scripts/package.sh scripts/test-caddy.sh scripts/test-install.sh scripts/test-runtime.sh scripts/fixtures/caddy-upstream.py
printf 'Поставка: %s/dist/personal-relay.tar.gz\n' "$ROOT"
