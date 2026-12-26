#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT"
if [[ $# -gt 1 || ( $# -eq 1 && $1 != --cli && $1 != --local ) ]]; then
  echo 'Usage: bash scripts/build-desktop.sh [--cli|--local]' >&2
  exit 2
fi
ASSETS="$ROOT/internal/desktop/ui/assets"
STAGING=$(mktemp -d "${TMPDIR:-/tmp}/relay-desktop-build.XXXXXXXX")
cleanup() {
  rm -rf "$STAGING"
  rm -f "$ASSETS/server.tar.gz" "$ASSETS/worker-amd64" "$ASSETS/worker-arm64" "$ASSETS/Dockerfile" "$ASSETS/start.sh" "$ASSETS/launch.sh" "$ASSETS/xdg-open"
}
trap cleanup EXIT
mkdir -p "$ROOT/dist"
bash scripts/package.sh
cp "$ROOT/dist/personal-relay.tar.gz" "$ASSETS/server.tar.gz"
for arch in amd64 arm64; do
  GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$ASSETS/worker-$arch" ./cmd/relay-worker
done
for f in Dockerfile start.sh launch.sh xdg-open; do cp "deploy/worker/$f" "$ASSETS/$f"; done
if [[ ${RELAY_TEST_PACKAGED:-0} == 1 ]]; then
  go test -count=1 -v ./internal/desktop/ui -run "^TestPackagedWorkerRuntimeIntegration$"
fi
if [[ ${1:-} == --local ]]; then
  CGO_ENABLED=0 go build -trimpath -o "$ROOT/dist/relay-desktop$(go env GOEXE)" ./cmd/relay-desktop
  exit 0
fi
if [[ ${1:-} == --cli ]]; then
  CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -X main.cliDefault=1' -o "$ROOT/dist/relay-cli$(go env GOEXE)" ./cmd/relay-desktop
  echo "Built $ROOT/dist/relay-cli$(go env GOEXE)"
  exit 0
fi
for arch in amd64 arm64; do
  mac="$STAGING/mac-$arch/Relay.app/Contents"
  mkdir -p "$mac/MacOS"
  GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$mac/MacOS/relay-desktop" ./cmd/relay-desktop
  cat > "$mac/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>CFBundleName</key><string>Relay Beta (unsigned)</string><key>CFBundleDisplayName</key><string>Relay Beta</string><key>CFBundleIdentifier</key><string>local.personal-relay.desktop</string><key>CFBundleExecutable</key><string>relay-desktop</string><key>CFBundlePackageType</key><string>APPL</string><key>CFBundleShortVersionString</key><string>0.1.0</string><key>NSHighResolutionCapable</key><true/></dict></plist>
PLIST
  tar -czf "$ROOT/dist/relay-desktop-macos-$arch-beta-unsigned.tar.gz" -C "$STAGING/mac-$arch" Relay.app
  win="$STAGING/windows-$arch"
  mkdir -p "$win"
  GOOS=windows GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -H=windowsgui' -o "$win/relay-desktop.exe" ./cmd/relay-desktop
  archive="$ROOT/dist/relay-desktop-windows-$arch-beta-unsigned.zip"
  if command -v zip >/dev/null; then
    rm -f "$archive"
    (cd "$win" && zip -q "$archive" relay-desktop.exe)
  else
    (cd "$win" && python3 -m zipfile -c "$archive" relay-desktop.exe)
  fi
  linux="$STAGING/linux-$arch"
  mkdir -p "$linux"
  GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$linux/relay-desktop" ./cmd/relay-desktop
  cat > "$linux/relay-desktop.desktop" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=Relay Beta
Comment=Защищённое подключение к Relay
Exec=relay-desktop
Terminal=false
Categories=Development;Network;
DESKTOP
  cat > "$linux/README.txt" <<'TEXT'
Relay Beta, неподписанная сборка. Распакуйте архив и запустите ./relay-desktop
из этой папки: откроется мастер в браузере. Требуется запущенный локальный Docker
и Ubuntu 24.04 с SSH-доступом. После закрытия вкладки запустите файл снова.
Для завершения соединения используйте кнопку «Завершить Relay».
Необязательно: для запуска из меню поместите relay-desktop в каталог из PATH,
а relay-desktop.desktop — в ~/.local/share/applications.
TEXT
  tar -czf "$ROOT/dist/relay-desktop-linux-$arch-beta-unsigned.tar.gz" -C "$linux" relay-desktop relay-desktop.desktop README.txt
done
printf 'Неподписанные бета-сборки: %s/dist\n' "$ROOT"
