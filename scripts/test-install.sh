#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
TEST_ROOT=$(mktemp -d)
trap 'rm -rf -- "$TEST_ROOT"' EXIT
mkdir -p "$TEST_ROOT/bin"
cat > "$TEST_ROOT/bin/docker" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$DOCKER_TEST_LOG"
case "$*" in
  'compose version --short') echo 2.40.0;;
  info*) exit "${DOCKER_TEST_OFFLINE:-0}";;
  *'up --build --detach --wait --wait-timeout 180') exit "${DOCKER_TEST_FAIL_UP:-0}";;
esac
FAKE
chmod +x "$TEST_ROOT/bin/docker"
export PATH="$TEST_ROOT/bin:$PATH"
export DOCKER_TEST_LOG="$TEST_ROOT/docker.log"
fixture(){
  local dir="$TEST_ROOT/$1"
  mkdir -p "$dir/deploy"
  cp "$ROOT/install.sh" "$dir/"
  cp "$ROOT/deploy/"*.yaml "$ROOT/deploy/Caddyfile" "$dir/deploy/"
  printf '%s' "$dir"
}
fail(){ echo "FAIL: $*" >&2; exit 1; }
for mode in api subscription both; do
 dir=$(fixture "$mode")
 key='test-key-$literal-`not-executed`-"quoted"'
 printf '%s\n' "$key" > "$TEST_ROOT/key"
 bash "$dir/install.sh" --mode "$mode" --domain relay.example.com --api-key-file "$TEST_ROOT/key" > "$dir/output" 2>&1 || { cat "$dir/output"; fail "$mode install"; }
 test -s "$dir/.env" || fail 'missing env'
 permissions=$(stat -c %a "$dir/.env" 2>/dev/null) ||
   permissions=$(stat -f %Lp "$dir/.env")
 test "$permissions" = 600 || fail 'unsafe file permissions'
 if [[ $mode != subscription ]]; then
  grep -Fx -- "ANTHROPIC_API_KEY=$key" "$dir/.env" >/dev/null || fail 'secret changed'
  grep -F -- "$key" "$dir/output" && fail 'secret printed'
 fi
 cp "$dir/.env" "$dir/before"
 if bash "$dir/install.sh" --mode "$mode" --domain relay.example.com --api-key-file "$TEST_ROOT/key" > "$dir/repeat" 2>&1; then fail 'overwrote existing install'; fi
 cmp "$dir/.env" "$dir/before" || fail 'changed credentials on repeat'
done
switch_dir="$TEST_ROOT/both"
if ! bash -c 'set -eu; source "$1/.client-subscription.env"; source "$1/.client-api.env"; test -z "${HTTPS_PROXY-}${HTTP_PROXY-}${https_proxy-}${http_proxy-}${ALL_PROXY-}${all_proxy-}"' _ "$switch_dir"; then
 fail 'switching subscription -> API leaves conflicting proxy variables'
fi
dir=$(fixture bad-domain)
if bash "$dir/install.sh" --mode api --domain 'bad;domain' --api-key-file "$TEST_ROOT/key" > "$dir/output" 2>&1; then fail 'bad domain accepted'; fi
test ! -e "$dir/.env" || fail 'invalid input wrote config'
dir=$(fixture offline)
if DOCKER_TEST_OFFLINE=1 bash "$dir/install.sh" --mode subscription > "$dir/output" 2>&1; then fail 'offline docker accepted'; fi
test ! -e "$dir/.env" || fail 'offline Docker wrote secrets'
dir=$(fixture failed-up)
if DOCKER_TEST_FAIL_UP=1 bash "$dir/install.sh" --mode subscription > "$dir/output" 2>&1; then fail 'failed up reported success'; fi
test -s "$dir/.env" || fail 'startup failure destroyed recovery config'
if grep -F 'Сервис запущен.' "$dir/output" >/dev/null; then fail 'false success'; fi
dir=$(fixture no-tty)
if bash "$dir/install.sh" --non-interactive > "$dir/output" 2>&1; then fail 'missing mode accepted'; fi
echo 'PASS: installer modes, secrets, validation, preflight, repeat and startup failure'
