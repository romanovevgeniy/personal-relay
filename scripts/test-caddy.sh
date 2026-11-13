#!/usr/bin/env bash
# Real Caddy, mock upstream only: no Anthropic traffic or credentials.
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
WORK=$(mktemp -d)
ID="relay-check-$$"
NET="$ID-net"; MOCK="$ID-mock"; CADDY="$ID-caddy"
cleanup(){ docker rm -f "$CADDY" "$MOCK" >/dev/null 2>&1 || true;docker network rm "$NET" >/dev/null 2>&1 || true;rm -rf -- "$WORK"; }
trap cleanup EXIT
docker network create "$NET" >/dev/null
docker run --detach --name "$MOCK" --network "$NET" --network-alias relay \
 -v "$ROOT/scripts/fixtures/caddy-upstream.py:/fixture.py:ro" \
 python:3.14-alpine python /fixture.py >/dev/null
docker run --detach --name "$CADDY" --network "$NET" \
 -p 127.0.0.1::80 -e GATEWAY_DOMAIN=http://localhost \
 -v "$ROOT/deploy/Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2-alpine >/dev/null
PORT=$(docker port "$CADDY" 80/tcp); BASE="http://$PORT"
READY=0
for ((i=0;i<50;i++)); do
 if curl --noproxy '*' -fsS -H 'Host: localhost' "$BASE/healthz" > /dev/null 2>&1;then READY=1;break;fi
 sleep 0.1
done
[[ $READY = 1 ]] || { docker logs "$CADDY";exit 1; }
FAIL=0
# Compare the effective proxy budget, not Caddyfile source text. A finite
# six-minute Caddy deadline contradicts accepted longer Go header budgets.
docker exec "$CADDY" caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile > "$WORK/config.json" 2>/dev/null
python3 - "$WORK/config.json" <<'PY' || FAIL=1
import json, sys
config = json.load(open(sys.argv[1]))
def walk(value):
    if isinstance(value, dict):
        if value.get("handler") == "reverse_proxy":
            timeout = value.get("transport", {}).get("response_header_timeout", 0)
            assert timeout == 0, "Caddy overrides the Go-owned response-header budget"
        for child in value.values():
            walk(child)
    elif isinstance(value, list):
        for child in value:
            walk(child)
walk(config)
PY
curl --noproxy '*' -sS -N --max-time 0.5 -H 'Host: localhost' "$BASE/sse" > "$WORK/stream" 2>/dev/null || true
grep -F 'event: ping' "$WORK/stream" >/dev/null || { echo 'FAIL: SSE not delivered before EOF'; FAIL=1; }
CANCELED=0
for ((i=0;i<20;i++)); do
 if docker exec "$MOCK" test -f /tmp/canceled;then CANCELED=1;break;fi
 sleep 0.1
done
if [[ $CANCELED != 1 ]];then echo 'FAIL: Caddy kept backend alive after client disconnect';FAIL=1;fi
curl --noproxy '*' -sS --max-time 0.5 -H 'Host: localhost' "$BASE/pending" > /dev/null 2>&1 || true
PENDING_CANCELED=0
for ((i=0;i<20;i++)); do
 if docker exec "$MOCK" test -f /tmp/pending-canceled;then PENDING_CANCELED=1;break;fi
 sleep 0.1
done
if [[ $PENDING_CANCELED != 1 ]];then echo 'FAIL: Caddy kept non-SSE backend alive after client disconnect';FAIL=1;fi
docker stop --time 1 "$MOCK" >/dev/null
CODE=$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' --max-time 5 -H 'Host: localhost' \
 -H 'X-Api-Key: dummy-gateway-secret-marker' "$BASE/error?dummy-private-query-marker")
[[ $CODE = 502 ]] || { echo "FAIL: expected 502, got $CODE"; FAIL=1; }
docker logs "$CADDY" > "$WORK/logs" 2>&1
if grep -E 'dummy-gateway-secret-marker|dummy-private-query-marker' "$WORK/logs" >/dev/null;then
 echo 'FAIL: Caddy error log contains request credential/query'; FAIL=1
fi
[[ $FAIL = 0 ]] || exit 1
echo 'PASS: real Caddy SSE, client cancellation and error-log privacy'
