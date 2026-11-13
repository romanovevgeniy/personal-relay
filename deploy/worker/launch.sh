#!/bin/bash
set -euo pipefail
session="${1:?session required}"
action="${2:?action required}"
mode="${3:?mode required}"
[[ "$session" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] || exit 2
case "$action" in new|resume) ;; *) exit 2;; esac
case "$mode" in api|both|subscription) ;; *) exit 2;; esac
exec 9>"$HOME/.session-$session.lock"
flock -n 9 || { echo "Session is already active" >&2; exit 1; }
export PATH="$HOME/.local/bin:$PATH"
if [[ ! -x "$HOME/.local/bin/claude" ]]; then
  echo 'Installing Claude Code through the protected connection...' >&2
  curl --fail --silent --show-error --location https://claude.ai/install.sh | bash
fi
if [[ "$mode" == api ]]; then
  export ANTHROPIC_BASE_URL=http://127.0.0.1:3129
  export ANTHROPIC_AUTH_TOKEN=local-placeholder
fi
if [[ "$action" == new ]]; then set -- --session-id "$session"; else set -- --resume "$session"; fi
exec "$HOME/.local/bin/claude" "$@"
