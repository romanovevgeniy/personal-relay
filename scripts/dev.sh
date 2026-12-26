#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname -- "${BASH_SOURCE[0]}")/.."
bash scripts/build-desktop.sh --local
app="./dist/relay-desktop$(go env GOEXE)"
"$app" cli doctor
exec "$app" "$@"
