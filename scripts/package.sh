#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
mkdir -p "$ROOT/dist"
# The server archive omits docs/. Keep language links local and resolve guides online.
readmes=$(mktemp -d)
trap 'rm -f "$readmes/README.md" "$readmes/README.ru.md"; rmdir "$readmes"' EXIT
for file in README.md README.ru.md; do
  sed -e 's|(docs/|(https://github.com/romanovevgeniy/personal-relay/blob/main/docs/|g' \
      -e 's|src="docs/|src="https://raw.githubusercontent.com/romanovevgeniy/personal-relay/main/docs/|g' \
      "$ROOT/$file" > "$readmes/$file"
  # Keep the archive stable when CLI repackages the same sources after Desktop.
  touch -r "$ROOT/$file" "$readmes/$file"
done
# Enumerate server-only inputs: embedding desktop assets here would recursively
# embed this archive into itself during subsequent desktop builds.
tar -czf "$ROOT/dist/personal-relay.tar.gz" -C "$ROOT" \
  Dockerfile .dockerignore .env.example go.mod go.sum \
  cmd/relay internal/config internal/gateway internal/tunnel \
  deploy/Caddyfile deploy/compose.yaml deploy/compose.api.yaml deploy/compose.subscription.yaml deploy/compose.local.yaml install.sh \
  scripts/build-server.sh scripts/check-deploy.sh scripts/package.sh scripts/test-caddy.sh scripts/test-install.sh scripts/test-runtime.sh scripts/fixtures/caddy-upstream.py \
  -C "$readmes" README.md README.ru.md
printf 'Поставка: %s/dist/personal-relay.tar.gz\n' "$ROOT"
