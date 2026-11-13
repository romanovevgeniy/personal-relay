#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
mkdir -p "$ROOT/dist"
tar -czf "$ROOT/dist/personal-relay.tar.gz" -C "$ROOT" \
  Dockerfile .dockerignore .env.example go.mod cmd internal deploy install.sh README.md scripts
printf 'Поставка: %s/dist/personal-relay.tar.gz\n' "$ROOT"
