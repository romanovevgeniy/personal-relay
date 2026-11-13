# Desktop Relay Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development. Implement tasks sequentially with TDD and a fresh scoped reviewer per task. No implementation subagents in parallel.

**Goal:** Работающий локальный Go-мастер с SSH-развёртыванием сервера, изолированными Claude/браузером, повторным подключением и продолжением сессии.
**Architecture:** Go desktop process serves embedded browser UI, stores profiles separately from credentials, and connects to VPS using SSH. Claude and its authorisation browser run in an unprivileged Docker worker with `--network none`. The sole data channel is a yamux session over `docker exec -i` stdio; no ordinary container networking or host VPN. Host opens remote API/CONNECT through SSH, worker's local proxies carry native HTTP/TLS. noVNC browser UI is delivered through a reverse stream, never by opening Anthropic in the ordinary host browser.
**Tech Stack:** Go 1.27, x/crypto/ssh v0.59.0, hashicorp/yamux v0.1.2, zalando/go-keyring v0.2.8, Docker, Chromium/Xvfb/noVNC in worker, embedded HTML/CSS/JS.
**Spec:** docs/superpowers/specs/2026-11-13-desktop-wizard-design.md (IP/recovery addendum has precedence).

## Global Constraints

- Preserve existing server functionality and tests; no real Claude account or paid model calls during tests.
- Worker network mode none, cap-drop ALL, no-new-privileges, unprivileged UID (default 1000, native Linux host owner UID/GID), no host network/PID/IPC, no Docker socket/device mounts, no published worker ports.
- All worker network access passes through stdio → host → SSH → VPS; loss of host/SSH leaves worker without external network.
- Default host networking unaffected; no VPN/firewall/route changes on user's computer.
- Official unmodified Claude Code and official browser auth flow; no extracting/interpreting OAuth credentials. Persistent Claude home volume, project bind mount only explicit selected directory.
- No secrets in argv, logs, browser persistence, URL, source, or release archives. Profile settings JSON permissions 0600/directory0700; credentials in native keyring when available; explicit memory-only fallback.
- No automatic replay of model POSTs, no second active process for the same session, stable profile/session IDs and project identity across restarts.
- Existing server default CONNECT allowlist retained. A separate `public-https` policy for app-owned loopback desktop deployment allows DNS hostnames on443 only, with the same complete public-IP validation and pinned dialing; never expose it publicly.
- Local Docker-compatible runtime is now required by strict isolation; installer detects it and links official GUI installation if missing, never claims Docker is unnecessary on the workstation. Mac OrbStack is supported via Docker API/CLI.
- Packaging builds macOS/Windows/Linux x64/arm64; cross-compilation is not live OS certification. Signing/notarization and real credentials remain external release gates, not silently bypassed.

## Shared interfaces

`internal/desktop/bridge` owns:
```go
type Request struct { Kind string `json:"kind"`; Target string `json:"target,omitempty"` }
type DialFunc func(context.Context, Request) (net.Conn,error)
func New(io.ReadWriteCloser, bool /* server */, DialFunc) (*Session,error)
func (*Session) Open(context.Context, Request) (net.Conn,error)
func (*Session) Close() error
func (*Session) Done() <-chan struct{}
func Worker(context.Context, io.ReadWriteCloser) error
```
Kinds: `connect` (DNS:443), `api` (empty target), `local` (only `browser` accepted in worker, maps127.0.0.1:6080). Host rejects incoming `local`; worker rejects `connect`/`api` incoming. Worker exposes CONNECT127.0.0.1:3128 and API127.0.0.1:3129. Worker public proxy never dials directly. Worker reverse stream preserves initial buffered bytes.

`internal/desktop/remote` owns:
```go
type Credentials struct { Host,User,Password,PrivateKey,Passphrase,Fingerprint,SudoPassword string; Port int }
type HostKeyError struct { Fingerprint string; Changed bool }
func Dial(context.Context,Credentials)(*Client,error)
type Deployment struct { ID,Mode,APIKey,GatewayToken,TunnelToken string; APIPort,TunnelPort int }
type Info struct { APIPort,TunnelPort int; Version string }
func (*Client) Provision(context.Context,Deployment,[]byte /* tar.gz server bundle */,func(string)) (Info,error)
func (*Client) Verify(context.Context,Info) error
func (*Client) DialRequest(context.Context,Info,Deployment,bridge.Request)(net.Conn,error)
func (*Client) Close() error
```
Dependency direction remote→bridge only for Request type. SSH handshake pinned fingerprint, typed unknown/changed key error, no IgnoreHostKey. Password auth, encrypted/unencrypted SSH private key and optional sudo. Session/proxy request output must be sanitized.

Host profile is owned by Task3, not shared through secret-filled JSON APIs. UI-facing public state and operation responses are JSON with redacted typed messages.

## Review Focus

- Bridge disconnect closes all active sockets; per-stream backpressure never causes an unbounded data queue or stdout logging corruption.
- Worker direct IPv4/IPv6/DNS/UDP cannot escape before/after bridge; image pulls/CLI downloads must not contact Anthropic directly from host.
- SSH HostKey callback checks before password auth; install retry preserves tokens and does not overwrite unowned deployments.
- Browser login stays in isolated Chromium; no open(host default browser, Anthropic URL) path exists.
- Persistent worker home/session survives stop/restart; reconnect cannot create a second active Claude session or silently switch project.

### Task 1: Isolated stdio transport

**Files:** internal/desktop/bridge/{session,worker,session_test,worker_test}.go, cmd/relay-worker/main.go.
**Produces:** shared bridge interface above. New automatically accepts incoming streams and calls supplied DialFunc. Bounded handshake (1KiB,5s), max32 active incoming streams, generic errors, context cancel and cleanup. Server=true uses yamux.Server, false Client. Worker uses Client; parent host Server.
- [ ] Write failing tests: concurrent binary streams, denied destination, handshake overrun, cancellation/disconnect, reverse browser forwarding; body/SSE opacity and no retries.
- [ ] Run package tests RED. Implement with yamux, buffered handshake reader and explicit ownership of stream lifecycle.
- [ ] Worker: CONNECT through Open(connect), API ReverseProxy through Open(api), browser reverse through loopback6080. No real network dial for external addresses in worker code.
- [ ] Run go test -race ./internal/desktop/bridge; whole suite PASS. Report evidence, no subagents. Commit only owned files.

### Task 2: SSH and server provisioning

**Files:** internal/desktop/remote/*, internal/config/config.go/tests, internal/tunnel/{tunnel,dial}.go/tests, cmd/relay/main.go (policy wiring).
**Consumes/produces:** exact remote interface above and Task1 bridge.Request.
- [ ] Write RED tests with in-process local SSH server for unknown/pinned/changed host key, password/key auth, cancellation; deployment input validation and secret-safe scripts/output.
- [ ] Implement scoped Ubuntu24.04 preflight, root/sudo, official Docker apt setup if absent, safe owner-marked `/opt/personal-relay-desktop/<ID>` installation. Bundle/config sent by SSH stdin, not argv. Profiles use stable ID and remote ports28080/28081 by default; existing port conflict is an error.
- [ ] Preserve existing tokens on reconnect; Provision idempotently builds server from transferred bundle (Docker builder image holds Go; no host Go prerequisite), mode API/subscription/both; both ports host loopback, no Caddy requirement. Public-https CONNECT policy explicit, shared hostname/public-IP validation. Default allowlist unchanged.
- [ ] Implement DialRequest via SSH to API/CONNECT loopback with gateway/proxy auth; preserve buffered response bytes and deadlines. Verify health without model calls.
- [ ] Run remote+server race tests and whole suite; report and commit.

### Task 3: Persistent isolated runtime and controller

**Files:** internal/desktop/profile/*, internal/desktop/runtime/*, internal/desktop/controller/*, deploy/worker/{Dockerfile,start.sh}, scripts/test-isolation.sh.
**Consumes:** Task1/2 interfaces. Runtime uses Docker CLI with argument arrays (no user shell interpolation). Controller accepts explicit server bundle and worker image/build context.
**Produces:** `profile.Store` settings/native vault; `runtime.Manager` create/inspect/attach/start browser/run/resume; `controller.Controller` methods Connect/Trust/Install/Reconnect/Disconnect/Launch/Browser/Status, all context-aware, progress events, single in-flight mutation.
- [ ] RED tests: safe profile ID/path/permissions, native vault failure fallback; Docker command construction (none/caps/user/volumes), inspect rejects unsafe existing containers, bounded stdio bridge attach, retained home/session IDs, no duplicate process; state machine and reconnect fail-closed.
- [ ] Worker image based on Debian with Chromium, Xvfb, x11vnc, noVNC/websockify, curl, bash, git. Browser ports only loopback inside none namespace; virtual display stays inside worker. Official Claude installed only after bridge via proxy (never download from host). Store home in app-named Docker volume; bind selected project only, not host credentials/Docker socket. No external network sidecars.
- [ ] Use packaged worker binary in image; remote Claude URL handled by isolated xdg-open/browser. Client state persistent; stdout bridge protocol never logs text.
- [ ] Integration isolation test in OrbStack: no direct IPv4/IPv6/DNS, positive stream forwarding to controlled fixture through stdio, after host pipe kill negative egress and preserved local state; compare host normal networking unaffected. No provider calls.
- [ ] Tests/race and whole suite PASS; report and commit.

### Task 4: Secure local UI, launchers and distribution

**Files:** internal/desktop/ui/*, internal/desktop/web/*, cmd/relay-desktop/*, scripts/build-desktop.sh, DESIGN.md, UX-CONTRACT.md, README.md.
**Consumes:** Task3 Controller. UI matches approved prototype `.superpowers/brainstorm/20322-1794576471/content/desktop-wizard-v1.html` with real asynchronous state and no simulated success.
- [ ] RED tests for bootstrap token/session/Host/Origin/CSRF, body bounds, credentials never returned, duplicate mutations, cancellation; routes status/connect/trust/install/reconnect/disconnect/launch/browser/check/quit.
- [ ] Implement loopback random-port server, embedded UI, cookie/CSRF security and CSP. App opens only local UI; browser auth noVNC proxied via bridge local/browser with session protection. No secrets browser storage/URL. Clear stages and actionable errors in Russian.
- [ ] Implement OS launch adapters: external terminal runs own binary `--terminal <validated profile ID>` which executes docker exec -it official claude with session-id/resume, no secret argv. Missing terminal/runtime explains installation; ordinary host Claude is never launched as fallback.
- [ ] Build .app (mac), .exe GUI (Windows), Linux executable+desktop launcher. Bundle server sources and worker binary/context; build server archive before app. No public release URL fabricated; unsigned beta labeled.
- [ ] Browser E2E real/local fixture success/failure/reconnect/keyboard/narrow/theme; no fake production progress. Native profile/session persistence tested.
- [ ] Fresh task review; address significant findings; commit.

### Task 5: Whole-system verification and release handoff

**Files:** scripts/tests as needed, docs/desktop-verification.md, plan ledger.
- [ ] Run full Go race/vet, existing install/Caddy/runtime checks, isolation test, SSH provisioning on disposable Ubuntu VM where available, desktop browser checks, six target builds.
- [ ] Fresh whole-branch review of all changes; fix significant findings with RED→GREEN regression tests, then whole suite.
- [ ] Archive desktop builds with checksums; preserve user's existing containers, remove own test fixtures. No external publication or real model calls.
- [ ] Document exactly what is live-tested versus cross-compiled and external signing/real login gates. Do not claim never-IP guarantee on untested OS.

## Execution ledger

Base c985a6e. Dedicated existing branch codex/personal-api-gateway, clean checkout. Root alone owns go.mod/go.sum and integration decisions. Each implementer edits only task files, never spawns other agents. Use /private/tmp/personal-relay-go-cache and GOPATH=/private/tmp/personal-relay-go-path. Sandbox escalations for local test sockets/Docker/git are already within authorized implementation/testing scope.

Ruling: strict isolation supersedes original no-local-Docker assumption; use existing Docker-compatible runtime with a none-network worker, not host VPN or per-process filtering with platform-dependent escape paths. Cost: local runtime installation and Linux worker execution environment; selected project mounted explicitly, ordinary host networking unchanged.
