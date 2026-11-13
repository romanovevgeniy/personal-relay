# Architecture fixes implementation plan

> **For agentic workers:** Use superpowers:executing-plans inline; follow test-driven-development and verification-before-completion.

**Goal:** Исправить четыре подтверждённых замечания из docs/architecture-review-2026-11-13.md.
**Architecture:** Сохранить текущие пакеты и один процесс. CONNECT владеет результатами обеих copy goroutine; dial делит общий срок между проверенными IP. Контейнерный deployment имеет фиксированные внутренние адреса. Лог фиксирует состояние до собственного cleanup.
**Tech Stack:** Go standard library, Docker Compose, Caddy, Bash.
**Spec:** docs/architecture-review-2026-11-13.md, пункты 1–4; исправления авторизованы пользователем.

## Global constraints

- Не менять OAuth-поведение, проверку DNS/IP, аутентификацию или прозрачность протокола.
- Все соединения по ошибке закрываются; нормальный TCP half-close сохраняется.
- DNS разрешается один раз, соединение — только с проверенными IP.
- RELAY_DEPLOYMENT=container задаётся Compose; enabled listeners обязаны быть :8080 и :8081.
- Standalone binary сохраняет изменяемые LISTEN_ADDR/TUNNEL_ADDR.
- Caddy не вводит собственный response_header_timeout, бюджет контролирует Go.

## Review focus

- Reset с обеих сторон освобождает слот, нормальный EOF позволяет отправить ответ.
- Отмена общего dial и исчерпание адресов не создают утечек и не обходят DNS policy.
- Успешный запрос отменяет свой context для cleanup, но не записывается aborted.
- Неисправная контейнерная конфигурация не может пройти healthcheck как healthy.
- Deployment contract проверяется на реальных контейнерах и адаптированной конфигурации Caddy.

### Task 1: CONNECT lifecycle
Files: internal/tunnel/tunnel.go, tunnel_test.go.
- [x] Добавить TCP-тесты reset клиента/upstream с освобождением слота, half-close с ответом.
- [x] Наблюдать RED reset-тестов на текущем коде.
- [x] Передавать error из copy goroutine; при ошибке закрывать обе стороны и ждать обе goroutine.
- [x] Проверить пакет с race detector, сохранить коммит.

### Task 2: IP fallback
Files: internal/tunnel/dial.go, dial_test.go.
- [x] Добавить тест зависшего первого и доступного второго IP, отмены и исчерпания списка.
- [x] Наблюдать RED fallback-теста.
- [x] Делить оставшийся общий deadline между оставшимися попытками; без deadline использовать 10s на попытку.
- [x] Проверить пакет с race detector, сохранить коммит.

### Task 3: Result logging
Files: internal/gateway/gateway.go, gateway_test.go.
- [x] Добавить синхронные тесты success/client cancel/budget timeout и освобождения context.
- [x] Наблюдать RED success-теста.
- [x] Зафиксировать aborted до собственного cancel; cleanup выполнять и при panic.
- [x] Проверить пакет с race detector, сохранить коммит.

### Task 4: Deployment configuration
Files: internal/config, deploy/compose.yaml, deploy/Caddyfile, scripts/test-caddy.sh, scripts/test-runtime.sh, README.md, .env.example, docs.
- [x] Добавить tests отказа контейнера от несовместимых enabled listener addresses и сохранения standalone-конфигурации.
- [x] Добавить проверку адаптированной Caddy config: нет более короткого backend header timeout.
- [x] Наблюдать RED на старой конфигурации.
- [x] Ввести RELAY_DEPLOYMENT=container, убрать timeout Caddy, документировать контракт и обновление старых установок.
- [x] Go race tests/vet, shell tests, Compose config, Linux builds, Docker build, Caddy/runtime tests — PASS.
- [x] Независимое ревью итоговых изменений; исправить существенные замечания с регрессионными тестами.
- [x] Обновить отчёт и архив, сохранить коммит, оставить ветку без внешней публикации.

## Progress

Начато на codex/personal-api-gateway, base d1baf98. Единственный исходный untracked файл — ранее подготовленный архитектурный отчёт; сохранить его в истории вместе с результатами исправлений.

## Verification results

- Task 1 RED: real TCP upstream reset retained slot; half-close reply was truncated. GREEN: packet-error closure and independent hijacked lifecycle, full tunnel race tests PASS. Commit 5a407ef.
- Task 2 RED: stalled first IP exhausted deadline. GREEN: per-attempt time budgets, cancellation/exhaustion and whole tunnel suite PASS. Commit e137633.
- Task 3 RED: status=200 logged aborted=true. GREEN: success/cancel/timeout and context cleanup PASS. Commit b38fe8d.
- Task 4 RED: incompatible container bind values accepted; effective Caddy config imposed a separate header deadline. GREEN: config tests and real invalid-container tests PASS, effective Caddy policy PASS.
- Final go test -race ./... -count=1 -timeout=30s, go vet, Linux amd64/arm64 builds, shell integration/syntax, Compose config, Docker build, real Caddy checks, runtime three modes + installer PASS.
- Fresh-context final review: no actionable findings; four fixes accepted. Reviewer's own TCP tests were restricted by sandbox; full escalated parent run above passed.
- Ruling: choose sequential IP attempts with divided remaining budgets rather than concurrent Happy Eyeballs — smaller lifecycle surface, preserves pinned DNS policy; a fallback may take the first attempt's share (up to roughly 5s for two IPs in a 10s deadline).
- Ruling: fixed enabled internal bind addresses only in container deployment; standalone custom addresses preserved. Prevents healthy-but-unreachable deployments and deliberately rejects unsupported custom container binds.
- No real credentials, model calls, publication or remote deployment performed.
