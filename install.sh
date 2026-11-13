#!/usr/bin/env bash
# Run from an extracted distribution: bash install.sh
set -euo pipefail
umask 077
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
MODE=''; DOMAIN=''; KEY_FILE=''; INTERACTIVE=1; API_KEY=''; LOCK_HELD=0
die(){ printf '%s\n' "$*" >&2; exit 1; }
usage(){ cat <<'HELP'
Запуск: bash install.sh
Без вопросов: bash install.sh --non-interactive --mode api|subscription|both
  --domain relay.example.com   Домен для API (DNS уже указывает на сервер)
  --api-key-file /path/to/key  Файл с API-ключом вместо ввода с терминала
Docker Engine и Docker Compose >= 2.30 должны быть установлены и запущены.
HELP
}
while [[ $# -gt 0 ]]; do
 case "$1" in
  --mode|--domain|--api-key-file)
   [[ $# -ge 2 ]] || die "Для $1 требуется значение."
   case "$1" in --mode) MODE=$2;; --domain) DOMAIN=$2;; --api-key-file) KEY_FILE=$2;; esac
   shift 2;;
  --non-interactive) INTERACTIVE=0; shift;;
  --help|-h) usage;exit 0;;
  *) die 'Неизвестный аргумент; используйте --help.';;
 esac
done
command -v docker >/dev/null || die 'Установите Docker Engine и Compose: https://docs.docker.com/engine/install/'
docker info >/dev/null 2>&1 || die 'Docker недоступен. Запустите Docker и проверьте права текущего пользователя.'
VERSION=$(docker compose version --short 2>/dev/null) || die 'Нужен Docker Compose >= 2.30.'
VERSION=${VERSION#v}; MAJOR=${VERSION%%.*}; REST=${VERSION#*.}; MINOR=${REST%%.*}
[[ $MAJOR =~ ^[0-9]+$ && $MINOR =~ ^[0-9]+$ ]] || die 'Не удалось определить версию Docker Compose.'
(( MAJOR > 2 || (MAJOR == 2 && MINOR >= 30) )) || die 'Обновите Docker Compose до версии >= 2.30 (нужен raw env_file).'
[[ -d "$ROOT/deploy" ]] || die 'Нужна полная поставка с каталогом deploy; отдельного install.sh недостаточно.'

# Refuse to overwrite any config, including a partially completed installation.
for FILE in .env .deploy.env .client-api.env .client-subscription.env; do
 [[ ! -e "$ROOT/$FILE" && ! -L "$ROOT/$FILE" ]] || die "Найден $FILE. Существующая установка сохранена; команды обновления — в README.md."
done
open_tty(){
 [[ $INTERACTIVE = 1 ]] || die 'Не хватает параметров для неинтерактивного запуска.'
 if ! { exec 3<>/dev/tty; } 2>/dev/null; then die 'Нет терминала. Укажите --mode, --domain и --api-key-file при необходимости.'; fi
}
if [[ -z $MODE ]]; then
 open_tty
 printf 'Режим: 1 — API-ключ, 2 — подписка Claude Code, 3 — оба [3]: ' >&3
 read -r MODE <&3 || die 'Ввод отменён.'
 case "$MODE" in 1) MODE=api;;2) MODE=subscription;;3|'') MODE=both;;esac
fi
case "$MODE" in api|subscription|both);;*)die 'Режим должен быть api, subscription или both.';;esac
valid_domain(){
 [[ ${#1} -le 253 && $1 == *.* && $1 != *..* && $1 != *[!a-zA-Z0-9.-]* && $1 != -* && $1 != *- && $1 != .* && $1 != *. ]] || return 1
 [[ $1 != *.-* && $1 != *-.* ]] || return 1
 [[ ! $1 =~ ^[0-9.]+$ ]] || return 1
 local label; local IFS=.; for label in $1; do [[ ${#label} -le 63 ]] || return 1; done
}
if [[ $MODE != subscription ]]; then
 if [[ -z $DOMAIN ]]; then open_tty;printf 'Домен API (например relay.example.com): ' >&3;read -r DOMAIN <&3 || die 'Ввод отменён.';fi
 valid_domain "$DOMAIN" || die 'Некорректный домен. Укажите имя без https://, порта и пути.'
 if [[ -n $KEY_FILE ]]; then
  [[ -f $KEY_FILE && -r $KEY_FILE && $(wc -c < "$KEY_FILE") -le 4096 ]] || die 'Файл API-ключа недоступен или слишком большой.'
  API_KEY=$(cat -- "$KEY_FILE")
 else
  open_tty;printf 'API-ключ Anthropic (ввод скрыт): ' >&3
  IFS= read -r -s API_KEY <&3 || die 'Ввод отменён.';printf '\n' >&3
 fi
 [[ -n $API_KEY && $API_KEY != *$'\n'* && $API_KEY != *$'\r'* && $API_KEY != [[:space:]]* && $API_KEY != *[[:space:]] ]] || die 'Пустой или некорректный API-ключ.'
fi
new_token(){ od -An -N32 -tx1 /dev/urandom | tr -d ' \n'; }
GATEWAY_TOKEN=''; TUNNEL_TOKEN=''
if [[ $MODE != subscription ]]; then GATEWAY_TOKEN=$(new_token);[[ ${#GATEWAY_TOKEN} = 64 ]] || die 'Не удалось создать токен.';fi
if [[ $MODE != api ]]; then TUNNEL_TOKEN=$(new_token);[[ ${#TUNNEL_TOKEN} = 64 ]] || die 'Не удалось создать токен.';fi

# mkdir is an atomic lock; noclobber below also protects against config races.
mkdir -- "$ROOT/.install.lock" 2>/dev/null || die 'Уже запущен установщик или осталась .install.lock. Проверьте его состояние.'
LOCK_HELD=1
cleanup(){ if [[ $LOCK_HELD = 1 ]]; then rmdir -- "$ROOT/.install.lock"; fi; }
trap cleanup EXIT
set -o noclobber
{
 printf 'MODE=%s\n' "$MODE"
 printf 'ANTHROPIC_API_KEY=%s\n' "$API_KEY"
 printf 'GATEWAY_TOKEN=%s\n' "$GATEWAY_TOKEN"
 printf 'TUNNEL_TOKEN=%s\n' "$TUNNEL_TOKEN"
 printf 'LISTEN_ADDR=:8080\nTUNNEL_ADDR=:8081\n'
 printf 'MAX_REQUEST_BYTES=33554432\nMAX_CONCURRENT_REQUESTS=8\nREQUEST_TIMEOUT=30m\nUPSTREAM_HEADER_TIMEOUT=5m\n'
} > "$ROOT/.env"
printf 'GATEWAY_DOMAIN=%s\nTUNNEL_PORT=8081\n' "$DOMAIN" > "$ROOT/.deploy.env"
if [[ $MODE != subscription ]]; then
 {
  printf "unset ANTHROPIC_API_KEY CLAUDE_CODE_OAUTH_TOKEN\n"
  printf 'unset HTTPS_PROXY HTTP_PROXY https_proxy http_proxy ALL_PROXY all_proxy NO_PROXY no_proxy\n'
  printf "export ANTHROPIC_BASE_URL='https://%s'\nexport ANTHROPIC_AUTH_TOKEN='%s'\n" "$DOMAIN" "$GATEWAY_TOKEN"
 } > "$ROOT/.client-api.env"
fi
if [[ $MODE != api ]]; then
 {
  printf 'unset ANTHROPIC_BASE_URL ANTHROPIC_AUTH_TOKEN ANTHROPIC_API_KEY CLAUDE_CODE_OAUTH_TOKEN\n'
  printf 'unset https_proxy http_proxy no_proxy ALL_PROXY all_proxy\n'
  printf "export HTTPS_PROXY='http://relay:%s@127.0.0.1:18081'\n" "$TUNNEL_TOKEN"
  printf 'export HTTP_PROXY="$HTTPS_PROXY"\nexport NO_PROXY=localhost,127.0.0.1,::1\n'
 } > "$ROOT/.client-subscription.env"
fi
unset API_KEY GATEWAY_TOKEN TUNNEL_TOKEN

COMPOSE=(docker compose --env-file "$ROOT/.deploy.env" -f "$ROOT/deploy/compose.yaml")
if [[ $MODE != subscription ]]; then COMPOSE+=(-f "$ROOT/deploy/compose.api.yaml");fi
if [[ $MODE != api ]]; then COMPOSE+=(-f "$ROOT/deploy/compose.subscription.yaml");fi
"${COMPOSE[@]}" config --quiet || die 'Проверка Compose не прошла. Конфигурация сохранена для исправления.'
if ! "${COMPOSE[@]}" up --build --detach --wait --wait-timeout 180; then
 die 'Контейнеры не готовы. Конфигурация сохранена; проверьте Docker logs и инструкции диагностики в README.md.'
fi
printf '\nСервис запущен.\n'
if [[ $MODE != subscription ]]; then
 printf 'API: https://%s (сертификат HTTPS может ещё выпускаться).\n' "$DOMAIN"
 printf 'Скопируйте .client-api.env на свою машину; выполните source .client-api.env и claude.\n'
fi
if [[ $MODE != api ]]; then
 printf 'Подписка: на своей машине откройте SSH-туннель:\n'
 printf '  ssh -N -o ExitOnForwardFailure=yes -L 18081:127.0.0.1:8081 USER@SERVER\n'
 printf 'В другом терминале: source .client-subscription.env; claude\n'
 printf 'Файл .client-subscription.env сначала скопируйте с сервера; вход /login выполняет сам Claude Code.\n'
 printf 'Для браузерного входа может отдельно потребоваться настроить сетевой маршрут браузера.\n'
fi
printf 'Профили содержат токены — храните их с правами 0600. Подробности: README.md.\n'
