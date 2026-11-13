#!/usr/bin/env bash
# Syntax/schema validation, does not require a running Docker daemon.
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
CHECK_DIR=$(mktemp -d)
trap 'rm -rf -- "$CHECK_DIR"' EXIT
cp -R "$ROOT/deploy" "$CHECK_DIR/"
printf 'MODE=both\nANTHROPIC_API_KEY=test\nGATEWAY_TOKEN=%064d\nTUNNEL_TOKEN=%064d\n' 0 0 > "$CHECK_DIR/.env"
printf 'GATEWAY_DOMAIN=relay.example.com\nTUNNEL_PORT=8081\n' > "$CHECK_DIR/.deploy.env"
for mode in api subscription both local; do
  args=(docker compose --env-file "$CHECK_DIR/.deploy.env" -f "$CHECK_DIR/deploy/compose.yaml")
  case "$mode" in
    api) args+=(-f "$CHECK_DIR/deploy/compose.api.yaml");;
    subscription) args+=(-f "$CHECK_DIR/deploy/compose.subscription.yaml");;
    both) args+=(-f "$CHECK_DIR/deploy/compose.api.yaml" -f "$CHECK_DIR/deploy/compose.subscription.yaml");;
    local) args+=(-f "$CHECK_DIR/deploy/compose.local.yaml");;
  esac
  "${args[@]}" config --quiet
done
echo 'PASS: Compose API/subscription/both/local configurations'
