#!/usr/bin/env bash
# OrbStack/Docker smoke checks with generated dummy credentials, no model calls.
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
WORK=$(mktemp -d)
ID="relay-runtime-$$"
CURRENT=''; INSTALLED=0
cleanup(){
 if [[ -n $CURRENT ]];then docker rm -f "$CURRENT" >/dev/null 2>&1 || true;fi
 if [[ $INSTALLED = 1 ]];then
  docker compose -p "$ID" --env-file "$WORK/.deploy.env" -f "$WORK/deploy/compose.yaml" \
    -f "$WORK/deploy/compose.subscription.yaml" down >/dev/null 2>&1 || true
 fi
 rm -rf -- "$WORK"
}
trap cleanup EXIT
TOKEN=$(printf '%064d' 0)
for mode in api subscription both; do
 CURRENT="$ID-$mode"
 docker run --detach --name "$CURRENT" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
   -e MODE="$mode" -e RELAY_DEPLOYMENT=container -e ANTHROPIC_API_KEY=dummy-upstream-key -e GATEWAY_TOKEN="$TOKEN" -e TUNNEL_TOKEN="$TOKEN" \
   -p 127.0.0.1::8080 -p 127.0.0.1::8081 personal-relay:local >/dev/null
 READY=0
 for ((i=0;i<30;i++));do if docker exec "$CURRENT" relay healthcheck >/dev/null 2>&1;then READY=1;break;fi;sleep 0.1;done
 [[ $READY = 1 ]] || { docker logs "$CURRENT";exit 1; }
 [[ $(docker exec "$CURRENT" id -u) = 65532 ]] || { echo 'FAIL: container runs as root';exit 1; }
 if docker exec "$CURRENT" sh -c 'echo unexpected > /tmp/relay-write-test' >/dev/null 2>&1;then echo 'FAIL: writable filesystem';exit 1;fi
 if [[ $mode != subscription ]];then
  ADDR=$(docker port "$CURRENT" 8080/tcp)
  CODE=$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' -X POST "http://$ADDR/v1/messages")
  [[ $CODE = 401 ]] || { echo "FAIL: API auth $CODE";exit 1; }
 fi
 if [[ $mode != api ]];then
  ADDR=$(docker port "$CURRENT" 8081/tcp)
  CODE=$(curl --noproxy '' -sS -o /dev/null -w '%{http_connect}' --max-time 5 \
    --proxy "http://$ADDR" --proxy-user "relay:$TOKEN" https://example.com 2>/dev/null || true)
  [[ $CODE = 403 ]] || { echo "FAIL: CONNECT allowlist $CODE";exit 1; }
 fi
 docker stop --time 3 "$CURRENT" >/dev/null
 [[ $(docker inspect --format '{{.State.ExitCode}}' "$CURRENT") = 0 ]] || { echo 'FAIL: unclean shutdown';exit 1; }
 docker rm "$CURRENT" >/dev/null;CURRENT=''
done

# Incompatible bind settings must fail at startup, rather than becoming
# healthy on a port that Compose/Caddy never reaches.
for mode in api subscription;do
 CURRENT="$ID-invalid-$mode"
 docker run --detach --name "$CURRENT" -e MODE="$mode" -e RELAY_DEPLOYMENT=container \
   -e ANTHROPIC_API_KEY=dummy-upstream-key -e GATEWAY_TOKEN="$TOKEN" -e TUNNEL_TOKEN="$TOKEN" \
   -e LISTEN_ADDR=:8090 -e TUNNEL_ADDR=:8091 personal-relay:local >/dev/null
 for ((i=0;i<30;i++));do
  [[ $(docker inspect --format '{{.State.Running}}' "$CURRENT") = false ]] && break
  sleep 0.1
 done
 [[ $(docker inspect --format '{{.State.Running}}:{{.State.ExitCode}}' "$CURRENT") = false:1 ]] || { echo 'FAIL: incompatible container bind accepted';exit 1; }
 docker rm "$CURRENT" >/dev/null;CURRENT=''
done

# Exercise the actual installer and Compose, not fake Docker. Archive is an
# explicit allowlist of source files; no working-tree credentials are copied.
bash "$ROOT/scripts/package.sh" >/dev/null
tar -xzf "$ROOT/dist/personal-relay.tar.gz" -C "$WORK"
INSTALLED=1
COMPOSE_PROJECT_NAME="$ID" bash "$WORK/install.sh" --non-interactive --mode subscription > "$WORK/install-output" 2>&1 || { cat "$WORK/install-output";exit 1; }
CID=$(docker compose -p "$ID" --env-file "$WORK/.deploy.env" -f "$WORK/deploy/compose.yaml" \
  -f "$WORK/deploy/compose.subscription.yaml" ps --quiet relay)
[[ -n $CID && $(docker inspect --format '{{.State.Health.Status}}' "$CID") = healthy ]] || { echo 'FAIL: installer container not healthy';exit 1; }
docker exec "$CID" sh -c 'test "$RELAY_DEPLOYMENT" = container'
docker exec "$CID" relay healthcheck
echo 'PASS: containers api/subscription/both, auth, nonroot/read-only, shutdown and real installer'
