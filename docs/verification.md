# Проверка первой версии

Дата: 2026-11-13. Среда: macOS arm64, Go 1.27.4, OrbStack / Docker 29.8.2.

| Проверка | Результат |
| --- | --- |
| `go test -race ./... -timeout=30s` | PASS, config/gateway/tunnel/command |
| `go vet ./...` | PASS |
| Linux amd64 и arm64, `CGO_ENABLED=0 go build` | PASS, статические ELF |
| `bash scripts/test-install.sh` | PASS, все режимы, сохранность секретов, ошибки, переключение профилей |
| `bash scripts/check-deploy.sh` | PASS, API/subscription/both/local |
| `docker build -t personal-relay:local .` | PASS |
| `bash scripts/test-caddy.sh` | PASS, настоящий Caddy и локальный Python upstream |
| `bash scripts/test-runtime.sh` | PASS, три режима контейнера и настоящий subscription installer |
| `bash -n install.sh scripts/*.sh` | PASS |

Проверено поведение API: auth, маршруты, headers, query и payload без
преобразования, SSE до завершения upstream, отмена, таймауты, конкурентность,
ограничение тела, отсутствие повторов/редиректов и утечек transport errors.
CONNECT: auth, точные домены/443, DNS/IP policy и закрепление IP, двусторонняя
передача включая buffered input, предел соединений, lifetime и закрытие.

Независимое ревью выявило утечку `X-Api-Key` в стандартных ошибках Caddy
и конфликт proxy-переменных при смене профиля. Оба дефекта воспроизведены
тестами и исправлены. Также удалена ненужная настройка `flush_interval -1`;
на проверенном образе отмена SSE и обычного ответа проходит с новой
конфигурацией. Сам дефект отмены со старой конфигурацией не воспроизведён.

В контейнерах проверены healthcheck, отказ без авторизации, блокировка
постороннего CONNECT-домена, UID 65532, read-only FS, завершение с кодом 0
после SIGTERM. Реальный установщик развернул здоровый subscription-контейнер.
Тестовые контейнеры и сети после проверки удалены. Существующий пользовательский
контейнер Postgres не изменялся.

**Не проверено:** доступ реального аккаунта/IP к Anthropic, платная генерация,
полный агентский цикл в живом Claude Code, подписочный браузерный вход и refresh,
публичные DNS/ACME-сертификаты, удалённая установка с опубликованного URL.
Тесты не отправляют модельные запросы в Anthropic. Перед использованием
необходимо пройти живую приёмку в своём окружении.
