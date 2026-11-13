# Personal Gateway Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** Личный Go-шлюз с API-режимом, CONNECT для официального Claude Code и интерактивным запуском одной командой из поставки.

**Architecture:** Один Go binary запускает API listener и/или CONNECT listener. API проходит через Caddy, CONNECT доступен через SSH forwarding. Установщик генерирует конфигурацию без получения OAuth credentials.

**Tech Stack:** Go 1.27, standard library, Bash, Docker Compose, Caddy 2.

**Spec:** docs/superpowers/specs/2026-11-13-api-gateway-design.md (дополнение имеет приоритет).

## Global Constraints

- Сервер не хранит OAuth credentials; вход — штатным Claude Code.
- Fixed Anthropic API upstream; CONNECT exact allowlist, 443, pinned public DNS.
- MAX_REQUEST_BYTES=33554432, MAX_CONCURRENT_REQUESTS=8, REQUEST_TIMEOUT=30m, UPSTREAM_HEADER_TIMEOUT=5m.
- Secrets never logged; no automatic model retries; SSE immediate flush.
- CONNECT только loopback на хосте; SSH для доступа с клиента.
- Docker prerequisite checked before asking for secrets; no implicit OS changes.

## Review Focus

- Дублирующиеся credentials/Connection headers не обходят аутентификацию.
- Непрерывный SSE и разрыв клиента освобождают слот и запрос upstream.
- CONNECT не обращается к частным IP при смешанных DNS-ответах и не теряет buffered bytes.
- Повтор установки, специальные символы ключа и отсутствие TTY не раскрывают и не портят секреты.
- SIGTERM закрывает hijacked CONNECT, которые net/http.Shutdown сам не отслеживает.

## Files

`cmd/relay/main.go` — запуск, healthcheck, shutdown.
`internal/config/` — env validation/defaults.
`internal/gateway/` — API auth/routing/proxy/limits.
`internal/tunnel/` — CONNECT auth/destination/dial/copy/lifecycle.
`install.sh`, `scripts/test-install.sh` — мастер и интеграционная проверка.
`deploy/`, `Dockerfile`, `.env.example` — конфигурация поставки.
`README.md` — запуск, два клиентских профиля, границы и диагностика.

### Task 1: Configuration and API gateway

**Files:** go.mod, internal/config/{config,config_test}.go, internal/gateway/{gateway,gateway_test}.go.
**Interfaces:** `config.Load(getenv func(string) string) (Config,error)`; `gateway.New(Options) (http.Handler,error)`; Options includes APIKey, Token, MaxBodyBytes, MaxConcurrent, RequestTimeout, HeaderTimeout, Logger; upstream injection unexported for tests.

- [x] Write tests for defaults, invalid configuration, missing API key in API mode, and subscription mode without API key.
- [x] Run `go test ./internal/config` and observe missing implementation; implement config.Load; rerun PASS.
- [x] Write API tests: routes/methods, dual auth, byte-for-byte forwarding, sanitized headers, upstream statuses/query, SSE before EOF, cancellation, body/concurrency/time limits, no retry, log privacy.
- [x] Run `go test ./internal/gateway`; observe missing implementation. Implement fixed-upstream ReverseProxy and tests' internal constructor.
- [x] Run `go test -race ./internal/...`; expected PASS. Save task result.

### Task 2: CONNECT tunnel

**Files:** internal/tunnel/{tunnel,tunnel_test}.go, internal/tunnel/{dial,dial_test}.go.
**Interfaces:** `tunnel.New(Options) (*Proxy,error)`; `(*Proxy).ServeHTTP`, `(*Proxy).Close()`; Options holds Token, MaxConcurrent, Lifetime; internal dial/public resolution hooks for tests only.

- [x] Write tests for CONNECT/Basic auth, exact hosts and port 443, special-address DNS rejection and pinned dial, byte transparency including hijack-buffered input, bounded sessions, shutdown.
- [x] Run `go test ./internal/tunnel`; expected missing implementation. Implement bounded CONNECT plus DNS checking and pinned dialing.
- [x] Run `go test -race ./internal/...`; expected PASS. Save task result.

### Task 3: Runnable service

**Files:** cmd/relay/{main,main_test}.go, Dockerfile, .dockerignore, .gitignore, .env.example, deploy/compose*.yaml, deploy/Caddyfile.
**Consumes:** config.Load, gateway.New, tunnel.New/Close.
**Produces:** binary `relay`, `relay healthcheck`, Compose api/subscription/both profiles.

- [x] Write startup/shutdown and healthcheck tests including forced cancellation of streaming/hijacked connections.
- [x] Run `go test ./cmd/relay`; expected FAIL. Implement signal-aware run, graceful shutdown 30s, healthcheck subcommand.
- [x] Configure nonroot read-only containers; API ingress via Caddy, tunnel port bound to host 127.0.0.1.
- [x] Run `go test -race ./...`, `go vet ./...`, Linux amd64/arm64 builds and `docker compose config --quiet`; expected PASS (image build requires available Docker daemon).

### Task 4: Installer and documentation

**Files:** install.sh, scripts/test-install.sh, scripts/package.sh, README.md.
**Consumes:** deploy templates and Compose service names from Task 3.
**Produces:** wizard with mode/domain/key questions, secret config and client instructions, release archive without secrets.

- [x] Write shell integration tests using fake Docker and isolated temp directories: dependency preflight, api/subscription/both, hidden secret source, no overwrite, bad domain, startup failure, package exclusions.
- [x] Run `bash scripts/test-install.sh`; expected FAIL. Implement installer with `/dev/tty` input, secret source file option for headless use, `umask 077`, `.env` raw format, generated random credentials, health wait.
- [x] Add Russian README with SSH tunnel, native login, browser routing caveat, API profile, safe update/rollback, honest publication prerequisite.
- [x] Run shell integration tests, `bash -n install.sh scripts/*.sh`, whole Go checks, Compose validation. Expected PASS; document unavailable runtime checks.
- [x] Fresh-context whole-project review; fix significant findings with regression tests and rerun checks.

## Execution decisions

User has repeatedly approved implementation and both modes. Execute inline without another permission round, preserving approval requirements only for external publication/deployment. Empty repository has no base commit or unrelated files: work on codex/personal-api-gateway in place; no redundant checkout. Git metadata changes need sandbox escalation. Docker daemon unavailable initially; do not equate Compose validation with container runtime verification.
