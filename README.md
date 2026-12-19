<p align="center"><strong>English</strong> · <a href="README.ru.md">Русский</a></p>

<p align="center">
  <img src="docs/assets/relay-header.en.svg" alt="Relay — Claude Code via your server" width="1120">
</p>
<p align="center"><strong>A personal Go gateway and setup wizard for Claude Code.</strong><br>Run the official client in an isolated workspace and route its traffic through your VPS.</p>
<p align="center"><a href="#getting-started">Getting started</a> · <a href="#documentation">Documentation</a> · <a href="docs/architecture.md">Architecture</a> · <a href="docs/desktop-verification.md">Beta checks</a></p>

> **Local beta.** Build from source. Public installers are pending. The build script targets
> macOS, Windows and Linux on amd64 and arm64. Live checks have covered macOS with
> OrbStack and Ubuntu arm64. Real Claude sign-in, native platform coverage and
> application signing are still pending. The wizard and VPS guide support Russian and English. Other guides are in Russian.

## What Relay does

| Feature | How it works |
| --- | --- |
| Guided setup | Choose a project, connect over SSH, verify the host fingerprint and install the gateway. |
| Two access methods | Use a server-side Anthropic API key, sign in through Claude Code with a subscription, or configure both. |
| Network isolation | Claude Code, its tools and the sign-in browser run in a Docker worker with `network=none`. Relay carries traffic over SSH to your VPS. |
| Session history | Reopen the wizard to return to the running service. Profiles and client data persist across restarts. |
| Recovery | If local setup fails after server installation, reconnect with your saved profile to reuse the deployment. |
| Credentials | SSH credentials stay in memory by default. You can opt into the system credential store. |

<p align="center"><img src="docs/assets/relay-desktop.png" alt="Relay wizard with new session, resume and protected browser controls" width="760"></p>

## Getting started

### Desktop wizard

You need a local Docker daemon, a project folder and SSH access to an Ubuntu 24.04
server with root or sudo privileges. On macOS, use Docker Desktop or OrbStack.
For one installation we recommend **2 vCPUs, 4 GB RAM, 30 GB SSD and a static IPv4 address**.
Desktop uses SSH and requires no domain. See [VPS requirements](docs/vps.en.md).

1. [Build the desktop archives](#development). Extract the archive in `dist/` for your OS and CPU. Open `Relay.app` on macOS, `relay-desktop.exe` on Windows or `./relay-desktop` on Linux.
2. Choose **English** in the header or keep the default Russian. Click **Проверить Docker** (Check Docker). Enter your SSH details, choose a project folder and select an access method.
3. Click **Проверить подключение** (Check connection). Compare the SSH fingerprint with your hosting provider’s records before confirming.
4. Click **Продолжить настройку** (Continue setup). Relay prepares the server and local worker. A ready status confirms connectivity only.
5. Click **Новая сессия** (New session). The first launch installs the official Claude Code client. If prompted, use **Открыть защищённый браузер** (Open protected browser) to sign in.

Closing the tab keeps Relay running. Launch the executable again to reopen the wizard.
Choose **Продолжить сессию** (Resume session) to return to a saved conversation.
Use **Завершить Relay** (Quit Relay) to stop the service.

### Updating a Desktop-managed server

Open a newer Desktop build and reconnect to your saved profile. The wizard compares the running server with the bundled version. For older or unversioned installations, finish active requests, choose **Update server** and confirm. **Later** postpones the update. Switching containers can interrupt requests. Relay reuses the server configuration and attempts rollback if verification fails. Reconnect to check the installed version if the result is unclear.

### Command-line client

Use the same profiles and Docker worker as Desktop from a terminal. Build from the
full repository with Go 1.27.5+, Bash and tar on the machine that holds your project.

```bash
bash scripts/build-desktop.sh --cli
./dist/relay-cli
```

Choose English or Russian and follow the numbered prompts. The wizard checks Docker,
helps you connect to a VPS and lets you review settings before installation. Select an
existing Desktop profile to reconnect. For direct commands, use

```bash
./dist/relay-cli doctor
./dist/relay-cli profile list
./dist/relay-cli status --json
```

For a new server, replace the example host and project path before running
`./dist/relay-cli init --name work --host vps.example.com --project ~/projects/work`.
Verify the SSH fingerprint with your provider before confirming. For an existing
Desktop profile use `./dist/relay-cli connect ID`. Start Claude Code with
`./dist/relay-cli claude` or add `--resume`. Use `browser` in a second terminal
for graphical sign-in and `quit` to stop the shared backend.
[All CLI commands (Russian)](docs/cli.md).

### Server only

For the Anthropic SDK or another client that supports a custom base URL, install
the API gateway on a Linux server with Docker Engine and Docker Compose **2.30+**.
Public API access requires an API key, a domain pointing to the server and inbound
TCP ports 80 and 443. Subscription mode uses SSH and CONNECT for the official
Claude Code client. It does not provide API access to other clients.

Run these commands on the server.

```bash
git clone https://github.com/romanovevgeniy/personal-relay.git
cd personal-relay
bash install.sh
```

A manual installation leaves client network isolation up to you.
See [server setup and maintenance](docs/server.md).

### Build the server from source on your VPS

The installer above already builds from source via Docker Compose. For a build only,
clone the repository or extract `personal-relay.tar.gz` and run **one** command
from its root instead of running `install.sh`.

| Command | Requires | Output |
| --- | --- | --- |
| `bash scripts/build-server.sh` | Bash and Go 1.27.5+ | Native executable `dist/relay` |
| `bash scripts/build-server.sh --docker` | Bash and Docker Engine | Local image `personal-relay:source` |

Neither command starts a service or modifies your deployment configuration.
The native executable reads environment variables directly. It does not load
`.env` automatically. For a local test, bind enabled listeners to
`127.0.0.1` using `LISTEN_ADDR` and `TUNNEL_ADDR`.
See the [standalone example](docs/server.md#самостоятельная-сборка-на-vps).

## Request path

```mermaid
flowchart LR
    subgraph Computer["Your computer"]
        UI["Relay · local wizard"]
        subgraph Worker["Docker worker · network=none"]
            Claude["Official Claude Code"]
            Browser["Sign-in browser"]
        end
        Claude -->|stdio bridge| UI
        Browser -->|stdio bridge| UI
    end
    UI -->|SSH| VPS["Your VPS · API / CONNECT"]
    VPS -->|HTTPS| Provider["Anthropic / sign-in services"]
```

Other applications keep their usual network connection. If Relay disconnects,
the worker has no direct fallback. Relay never automatically retries model requests.

## Beta limitations

- Isolation covers only the Relay workspace. Your regular browser and external clients use the host network.
- Bring your own Anthropic access and VPS. Relay cannot guarantee that the provider will accept your server IP.
- Agent commands run in a Linux container with access to the selected project folder. Host tools are unavailable unless installed in the container.
- On the tested OrbStack setup, Chromium runs without its internal renderer sandbox. Container controls include a non-root user, `network=none`, dropped capabilities, seccomp and no-new-privileges.
- Tests on one configuration cannot rule out IP leaks across platforms. The full network test matrix, live OAuth/SSO, native Windows and Linux testing and signing remain release requirements.

See the [isolation decision](docs/decisions/0001-desktop-isolation.md) and [verification report](docs/desktop-verification.md).

## Support Relay

Relay is free to use. A GitHub star helps others find it. If something breaks, share the steps to reproduce it and your OS version. Remove credentials and personal details first.

<!-- support:actions -->
[Star on GitHub](https://github.com/romanovevgeniy/personal-relay) · [Report an issue](https://github.com/romanovevgeniy/personal-relay/issues/new)
<!-- /support:actions -->

## Development

Use Go 1.27.5+, Bash, tar and either zip or Python 3. Python 3 verifies the archives. Integration tests also require Docker.
From the repository root, run

```bash
go test -race ./...
go vet ./...
bash scripts/build-desktop.sh
python3 scripts/check-desktop-artifacts.py
```

The build produces six unsigned desktop archives and a server bundle in `dist/`.
A plain `go run ./cmd/relay-desktop` opens the UI without the embedded components required for installation.

## Documentation

The [documentation index](docs/README.md) and detailed guides are in Russian. The [VPS guide](docs/vps.en.md) is also available in English.

| Guide | Topics |
| --- | --- |
| [Choosing a VPS](docs/vps.en.md) | Resources, Ubuntu, SSH, ports and server location |
| [First steps](docs/getting-started.md) | Setup, sign-in, new sessions and recovery |
| [Architecture](docs/architecture.md) | Components, data flow and trust boundaries |
| [Server](docs/server.md) | Manual installation, API, CONNECT, updates and configuration |
| [Troubleshooting](docs/troubleshooting.md) | Docker, SSH, credentials and diagnostics |
| [Development](docs/development.md) | Builds, tests, source layout and contributions |
| [Beta verification](docs/desktop-verification.md) | Completed checks and outstanding release requirements |

Relay is an independent project and is not affiliated with Anthropic.
