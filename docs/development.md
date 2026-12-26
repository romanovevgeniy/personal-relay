# Разработка

[← Документация](README.md) · [Архитектура](architecture.md)

## Локальный запуск Desktop

Из корня репозитория запустите `./scripts/dev.sh`. Скрипт собирает приложение для текущей ОС с серверным архивом и двумя worker, выполняет `cli doctor` и открывает мастер. Для запуска без браузера добавьте `--no-open`. Перед перезапуском завершите прежний Relay через мастер, иначе откроется уже работающая версия.

По умолчанию Relay предпочитает Docker. На Linux поддерживается локальный Podman без root, в том числе при установленном podman-docker или стандартном сокете Podman в DOCKER_HOST. Явный Docker-контекст или другой DOCKER_HOST сохраняет выбор Docker. Задать движок вручную можно через `RELAY_ENGINE=podman ./scripts/dev.sh` или `RELAY_ENGINE=docker ./scripts/dev.sh`. Для Podman нужны локальные пользовательские пространства имён и доступ к папке проекта. Уберите CONTAINER_HOST и CONTAINER_CONNECTION. Удалённый сервер по-прежнему использует Docker.

При SELinux Enforcing доступ к файлам может быть запрещён. Только для отдельной рабочей копии можно передать `RELAY_PODMAN_RELABEL=/абсолютный/путь/к/копии ./scripts/dev.sh` и выбрать эту папку при создании worker. Podman рекурсивно меняет метки файлов на приватные для контейнера. Не указывайте домашний каталог или папку, которую используют другие контейнеры. По умолчанию метки не меняются.

Для проверки контейнера на Alpine выполните `RELAY_TEST_PODMAN=1 go test -count=1 ./internal/desktop/runtime -run TestLocalPodmanWorker`. Полный тест с Chromium запускается командой `RELAY_ENGINE=podman RELAY_TEST_PACKAGED=1 bash scripts/build-desktop.sh --local`.

На Linux поддерживаются GNOME Terminal, Konsole, xterm и Kitty. Для проверки восстановления при SELinux Enforcing добавьте `RELAY_TEST_SELINUX=1` к тесту Alpine только на системе, где обычный bind mount временного каталога недоступен. Для проверки изоляции готового локального образа используйте следующее.

```bash
RELAY_ENGINE=podman RELAY_TEST_ISOLATION=1 RELAY_WORKER_IMAGE=localhost/personal-relay-worker:desktop-v1 \
  go test -race -count=1 -v ./internal/desktop/runtime -run '^TestIsolationIntegration$'
```

## Подготовка

- Go 1.27.5+; зависимости зафиксированы в `go.mod` и `go.sum`.
- Bash, tar и один из инструментов (zip или Python 3) для дистрибутивов. Python 3 для части проверок.
- Локальный Docker/OrbStack для интеграционных тестов.

```bash
git clone https://github.com/romanovevgeniy/personal-relay.git
cd personal-relay
go test -race ./...
go vet ./...
```

Обычные Go-тесты используют локальные сокеты и фикстуры. Для них не нужны
Anthropic account/API-key. Sandbox среды разработки может требовать отдельного
разрешения на loopback bind и Docker.

## Сборка

```bash
# Серверная поставка: исходники и установщик
bash scripts/package.sh

# Все шесть desktop-архивов + server bundle
bash scripts/build-desktop.sh

# Форматы/архитектуры/состав архивов и SHA256SUMS
python3 scripts/check-desktop-artifacts.py
```

| Выход | Содержимое |
| --- | --- |
| `dist/personal-relay.tar.gz` | Серверные исходники, deployment и установщик. |
| `dist/relay-desktop-macos-{amd64,arm64}-beta-unsigned.tar.gz` | `Relay.app`. |
| `dist/relay-desktop-windows-{amd64,arm64}-beta-unsigned.zip` | GUI executable. |
| `dist/relay-desktop-linux-{amd64,arm64}-beta-unsigned.tar.gz` | Executable, необязательный desktop launcher и инструкция. |
| `dist/SHA256SUMS` | Контрольные суммы после проверки артефактов. |

Build script встраивает server-only архив и оба Linux worker binary.
Архитектура worker выбирается по Docker daemon, а не по архитектуре приложения.
Временные генерируемые assets очищаются после сборки и не коммитятся.
## Локальный запуск

Для просмотра интерфейса выполните `go run ./cmd/relay-desktop` из корня репозитория.
Без встроенных компонентов мастер покажет предупреждение на первом экране.
Для установки на VPS используйте архив, собранный через `scripts/build-desktop.sh`.

Например, на Linux x86-64 после сборки из корня репозитория выполните

```bash
mkdir -p dist/linux-amd64
tar -xzf dist/relay-desktop-linux-amd64-beta-unsigned.tar.gz -C dist/linux-amd64
cd dist/linux-amd64
./relay-desktop
```

Для Linux arm64 замените `amd64` на `arm64`. Приложение выбирает свободный
локальный порт. Для повторного входа запустите тот же файл ещё раз.
Если браузер не открылся, см. [ручной вход в мастер](troubleshooting.md#ручной-вход-в-мастер).

Перекрёстная сборка не подтверждает native GUI, vault, terminal, picker или ACL.
Подпись, notarization и публичный релиз выполняются отдельно.

## Версия сервера в Desktop

Перед выпуском изменённого серверного компонента увеличьте `ServerVersion` в
`internal/desktop/remote/version.go` и пересоберите Desktop с новым архивом.
Формат версии — три числа через точку, без префикса и суффикса.
Источник версии установленного сервера — Docker-метка `personal-relay.version`.
Версия из локального профиля при восстановлении перепроверяется по SSH.

Обновление предполагает совместимые порты, токены, формат env и протокол.
Оно не выполняет миграций. До подтверждения замены скрипт ожидает локальные
проверки контейнера и проверку через SSH. Откат зависит от выполнения
скрипта и доступности Docker. После аварийной перезагрузки VPS во время
переключения может потребоваться ручное восстановление.

## Интеграционные проверки

```bash
bash scripts/test-install.sh
bash scripts/check-deploy.sh
docker build -t personal-relay:local .
bash scripts/test-caddy.sh
bash scripts/test-runtime.sh

# Собирает дистрибутив и проверяет настоящий packaged worker
RELAY_TEST_PACKAGED=1 bash scripts/build-desktop.sh
```

`test-isolation.sh` требует заранее собранного `relay-desktop-worker:test`
или переменной `RELAY_WORKER_IMAGE`. Проверки создают собственные контейнеры,
тома и сети; не используйте реальные credentials в фикстурах.

Матрица фактических результатов: [desktop-verification.md](desktop-verification.md).
Она отдельно отмечает headless/UI, Docker, SSH/VPS и ещё не выполненные проверки.

## Устройство исходников

```text
cmd/
  relay/             сервер
  relay-desktop/     desktop process, owner lock и reopen IPC
  relay-worker/      stdio worker
internal/
  config/ gateway/ tunnel/       серверные модули
  desktop/
    bridge/                      мультиплексированный канал
    controller/                  workflow и checkpoints
    profile/                     настройки и vault policy
    remote/                      SSH, Provision, Recover
    runtime/                     Docker, inspect и запуск
    ui/ web/                     HTTP-защита и интерфейс
```

## Изменения и pull requests

Сохраняйте сетевые ограничения worker и отсутствие direct fallback. Не добавляйте
повторы модельных POST, извлечение OAuth credentials, секреты в argv/логах и
автоматическое ослабление ограничений ОС. Исправления lifecycle сопровождайте
регрессией конкретного сценария: cancel, reopen, checkpoint или восстановление.

Перед PR запустите соответствующие Go/race-проверки; для packaging/runtime —
реальный Docker regression. Опишите, что изменилось, как проверено и какие
native/live проверки ещё не выполнены. Не представляйте cross-build как их замену.

## Добровольные донаты

Публичные ссылки задаются в [support.json](../support.json). Файл попадает в Git.
Не добавляйте ключи API, токены входа, приватные ссылки кабинета или платёжные реквизиты.

- В массив `donations` добавьте до четырёх объектов с полями `name` (название сервиса) и `url` (публичная HTTPS-страница приёма донатов). При пустом массиве доступны только бесплатные действия, а в `.github/FUNDING.yml` нет активных ссылок.
- После изменения файла выполните из корня репозитория

```bash
python3 scripts/support.py
python3 scripts/support.py --check
python3 -B -m unittest discover -s scripts -p 'test_support.py'
```

Проверьте изменения в двух README, HTML мастера и `.github/FUNDING.yml`.
Сохраните их вместе с конфигурацией и пересоберите Desktop. Уже выпущенные приложения
не загружают ссылки удалённо. Для кнопки Sponsor после добавления донатов проверьте
[настройки спонсорства репозитория](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/displaying-a-sponsor-button-in-your-repository).
