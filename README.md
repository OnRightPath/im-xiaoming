<p align="center">
  <img src="docs/images/icon.png" alt="im 小明 icon" width="88" />
</p>

<h1 align="center">im 小明</h1>

<p align="center">
  <strong>A human-friendly AI workbench built on a Dialogue-Hub &amp; Multi-Spoke architecture</strong><br />
  Single-binary Go server · Vue 3 Liquid Glass SPA · Native macOS &amp; Android clients · Multi-agent ACP orchestration
</p>

<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-PolyForm_Noncommercial_1.0.0-blue.svg" alt="License: PolyForm Noncommercial 1.0.0" /></a>
  <img src="https://img.shields.io/badge/Go-1.25+-00ADD8.svg" alt="Go 1.25+" />
  <img src="https://img.shields.io/badge/Vue-3.5-4FC08D.svg" alt="Vue 3.5" />
  <img src="https://img.shields.io/badge/Protocol-ACP-6366F1.svg" alt="Agent Client Protocol" />
  <a href="https://linux.do"><img src="https://img.shields.io/badge/Community-LINUX%20DO-1C1C1E.svg" alt="LINUX DO Community" /></a>
</p>

<p align="center">
  <img src="docs/images/hero-cover.jpg" alt="im 小明 hero cover" width="100%" />
</p>

---

## Overview

**im 小明** turns local and CLI AI coding agents into a calm, collaborative, cross-device studio. **Dialogue** connects four workspaces for explanations, editing, notes, and planning.

- **Dialogue Hub & Multi-Agent Collaboration** — Connect real ACP-compatible agents (`Antigravity`, `OpenAI Codex`, `Kimi Code`, `Claude Code`, `Pi Agent`, `OpenCode`, and custom ACP backends). Mention `@agent` in the same thread to hand off or collaborate across models, queue messages idempotently, and approve tool calls or answer interactive questions inline.
- **Interactive Whiteboard** — Highlight any confusing concept or ask directly to launch progressive *"draw-while-teaching"* SVG explanations (`steps` / `draw`) and self-contained sandboxed interactive simulations (`interactive`).
- **Instant-Edit Canvas & Visual Pointing** — Open Markdown, code, DOCX (with tracked redline co-editing), PDF, spreadsheets, live HTML previews, Git diffs, media, or sandboxed PTY terminals beside the conversation. Point directly at rendered DOM elements or highlight passages to instruct agents with proofread annotations and accept changes via in-place red/green diffs.
- **Notes** — Capture ideas in a journal-backed inbox and bring them into a conversation or add them to your agenda.
- **[Agenda](docs/agenda-architecture.md)** — Plan tasks, meetings, and ongoing checks. Type `/agenda tomorrow 15:00 team meeting` to preview an item. Relative actions move with the meeting. Results and approvals stay in Agenda.
- **Event-Sourced Kernel, Sandboxing & Native MCP** — Per-tenant append-only SQLite WAL journal (`lastSeq` catch-up & gzip snapshots), automatic Git workspace snapshots (`refs/im-xiaoming/snapshots`), Linux `bwrap` namespace isolation, in-app coding-agent authentication & relay management, and session-scoped native MCP tools.

---

### AI tools

In supported chat sessions the host provides [native MCP tools](docs/native-mcp.md) for workspace context, whiteboards, notes, canvas, collaboration and schedules.

## Visual Tour

<table>
  <tr>
    <td width="50%">
      <img src="docs/images/dialogue-day.jpg" alt="Multi-agent dialogue in day mode" width="100%" />
      <p align="center"><sub><b>Dialogue Hub (Day)</b> — Multi-agent <code>@mention</code> collaboration in Titanium Glacier Liquid Glass</sub></p>
    </td>
    <td width="50%">
      <img src="docs/images/whiteboard.jpg" alt="Interactive whiteboard step-by-step teaching" width="100%" />
      <p align="center"><sub><b>Interactive Whiteboard</b> — Step-by-step progressive SVG explanations</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/images/canvas-pointing.jpg" alt="Live canvas and visual DOM pointing" width="100%" />
      <p align="center"><sub><b>Live Canvas &amp; Pointing (Night)</b> — Click any rendered element to give surgical instructions</sub></p>
    </td>
    <td width="50%">
      <img src="docs/images/canvas-diff.jpg" alt="In-place red and green diff acceptance" width="100%" />
      <p align="center"><sub><b>Instant-Edit Diff</b> — In-place red/green diff review with one-click acceptance</sub></p>
    </td>
  </tr>
</table>

<details>
<summary>More screenshots (Night Ambient Attention Queue &amp; Split Workspace)</summary>
<br />
<table>
  <tr>
    <td width="50%">
      <img src="docs/images/dialogue-night.jpg" alt="Night ambient starry sky and attention queue" width="100%" />
      <p align="center"><sub><b>Night Mode &amp; Attention Queue</b> — Background agent runs &amp; pending acceptances at a glance</sub></p>
    </td>
    <td width="50%">
      <img src="docs/images/workspace-dark.jpg" alt="Dark mode split dialogue and live web preview" width="100%" />
      <p align="center"><sub><b>Split Workspace</b> — Dialogue and interactive web preview side-by-side</sub></p>
    </td>
  </tr>
</table>
</details>

---

## Quick Start

### Prerequisites

- **Go** `1.25+` (matching [`go.mod`](go.mod))
- **Node.js** `20+` and **npm**
- **Git** (for automatic workspace snapshots)
- *(Optional, Linux)* **`bwrap`** (`bubblewrap`) for OS-level namespace sandboxing
- *(Optional)* One or more ACP-compatible agent CLIs installed on the host (auto-discovered on startup, or configured in **Settings → ACP Agents**).

### Build & Run

```bash
git clone https://github.com/OnRightPath/im-xiaoming.git
cd im-xiaoming

# 1. Install frontend dependencies
(cd web && npm ci)

# 2. Typecheck, test, build frontend, embed SPA, vet & test Go, build single binaries
./scripts/build.sh

# 3. Start the server (defaults to http://127.0.0.1:20204)
./bin/im-xiaoming
```

On first boot, if `IM_XIAOMING_ADMIN_PASS` is not set, a cryptographically random password for the bootstrap admin (`admin` by default) is generated and printed once in the startup log.

To run with custom host/port or data directory:

```bash
IM_XIAOMING_ADMIN_USER=admin \
IM_XIAOMING_ADMIN_PASS="change-this-password" \
./bin/im-xiaoming --host 127.0.0.1 --port 20204 --data-dir ~/.im-xiaoming
```

### Create an ACP agent

In **Settings → ACP agents → New agent**, select a provider and a connection. The form suggests a name, an unused ID and a launch command. Open **Advanced settings** for custom commands, arguments and environment variables.

- **Claude** supports local accounts and saved Claude relays. Enter an HTTPS origin. The client adds the messages endpoint. Edit the agent to switch relays. Rotating a key affects every Claude agent using that relay.
- **Codex** initializes a separate account directory when created with a saved relay. Use the account panel for subsequent changes.
- **Sandbox** lists compatible provisioned profiles. Multiple agents can share a profile. Allow the relay domain in the profile before selecting it. Sandbox agents and agents created with a saved relay start as admin-only. The connection test checks ACP startup and handshake only.

### Isolated ACP agents

[On-demand KVM](docs/kvm-isolation.md) is opt-in and needs a separate guest with Runner v3. The [deployment templates](deploy/isolated/kvm/README.md) enable approved VirtioFS edits, independent Git worktrees and snapshot rollback. Direct edits affect host files immediately, including ignored files outside snapshot coverage. The following instructions cover the default copy workflow.

Admins register execution profiles in `isolated-agents.json` in the data directory. Each turn starts a disposable container without the host workspace, terminal, MCP servers or Docker socket. An unavailable agent stops the turn. For automatic titles, the same isolated agent gets an empty workspace and only its approved exchange.

Queued messages, edits and retries stop if the isolated recipients change or delivery would cross between native and isolated agents. Upgrades recover older queues from the journal. Resend legacy mentions whose original recipients cannot be verified. Send separate messages to native and isolated agents. Isolated exchanges remain searchable locally and are excluded from cloud semantic indexing and native agent history.

- **Before sending**, check the execution location, image digest and effective domains on the approval card. Files and history are off by default. Select files and optionally include up to six approved exchanges with this agent. Git projects offer tracked files and additions accepted in Canvas. Check project instructions for identifying details that the scanner may miss.
- **After approval**, the server verifies selected files, workspace, image, launch settings and credentials. A change requires a new request. With `ANTHROPIC_API_KEY`, the host keeps the Claude key. The guest receives a per-run token for messages and token counting at the selected relay or `api.anthropic.com` via the configured loopback SOCKS5 server. Other agents using custom credentials expose them to scripts in the guest.
- **Before writing**, review the diff in Canvas. Each file replacement is atomic. A failed batch attempts to undo completed writes and preserves conflicting edits. Interrupted writes can be recovered in Canvas. Review and rollback expire after 24 hours. Local containers share the host kernel. Providers can still associate accounts and network egress. For a separate kernel, use a trusted VM as the SSH target.

#### Installation and upgrades

Prepare a trusted `local/claude-work:latest` base image with Node.js and `/usr/local/bin/claude` on the Docker host. Upgrade the guest `im-runner` to protocol v2 before using the Claude key gateway. Older runners reject the new request.

```bash
CGO_ENABLED=0 GOOS=linux ./scripts/go.sh build -trimpath -o deploy/isolated/im-runner ./cmd/im-runner
docker build -t local/im-claude:1.2.0 deploy/isolated
```

For a new installation, copy the [example profile](deploy/isolated/isolated-agents.example.json) into the data directory with mode `0600`. Keep existing profiles when upgrading. Update the image, loopback proxy and execution location in **Settings → ACP agents**. Save the key separately through the agent sign-in control. Disabled options remain inactive in `paused`. Saving closes sessions for all agents using that profile. Adding or removing deployment profiles requires a restart. Agents created from existing profiles are available immediately.

---

## Configuration

Key environment variables (all optional; CLI flags `--host`, `--port`, `--data-dir`, `--web-dist`, `--studio-agent` override defaults):

| Variable | Default | Description |
| --- | --- | --- |
| `IM_XIAOMING_HOST` | `127.0.0.1` | Bind host address |
| `IM_XIAOMING_PORT` | `20204` | HTTP/WebSocket listen port |
| `IM_XIAOMING_DATA_DIR` | `~/.im-xiaoming` | Control DB, tenant journals, snapshots, and state |
| `IM_XIAOMING_WORKSPACES` | `<DATA_DIR>/workspaces` | Default workspace root for tenants |
| `IM_XIAOMING_ADMIN_USER` | `admin` | Bootstrap admin username |
| `IM_XIAOMING_ADMIN_PASS` | *(random once)* | Bootstrap admin password |
| `IM_XIAOMING_COOKIE_SECURE` | `false` | Set `true` behind HTTPS reverse proxy |
| `IM_XIAOMING_ALLOWED_ORIGINS` | *(same-origin)* | Comma-separated extra WebSocket/CORS origins |
| `IM_XIAOMING_SANDBOX` | `auto` | Linux `bwrap` sandbox mode: `auto` \| `strict` \| `disabled` |
| `IM_XIAOMING_NON_ADMIN_AUTH_POLICY` | `isolated` | Non-admin agent credential policy: `isolated` \| `shared-ro` |

With `shared-ro`, the host CLI renews shared OAuth logins. The server copies access tokens to separate member runtime directories and strips recognized refresh tokens. Static API keys are still shared. Enable this only for trusted members. Use `isolated` for personal logins.

**Upgrading Codex accounts** — Admins who relied on a terminal login in `~/.codex` need to sign in once inside im-xiaoming. The default login lives in `<DATA_DIR>/agent-auth/codex/default`. First use imports configuration and static API keys, skips terminal OAuth credentials, and preserves the original session history, `AGENTS.md`, and SQLite paths. Dedicated accounts keep their existing directories. Keep these directories exclusive to im-xiaoming. Under `isolated`, each member's login moves to `<DATA_DIR>/agent-auth/codex/user-<ID>` on first use. Quota caches are separate per member.

The server renews Codex logins under a cross-process lock per account. It attempts renewal after seven days or within 65 minutes of expiry, capping the lead time at half the known token lifetime. Chat, title, side-question, and quota processes receive no usable refresh token. Quota checks use a server-private directory. When credentials change during a long turn, the next turn starts a new process. Failed requests are never replayed automatically. If a refresh token is revoked, sign in again inside im-xiaoming.

If Kimi already rejected the old credentials, sign in once on the host after upgrading. CLIs that cannot renew during a quota check or session initialization may need a host login update. Existing member directories remain intact. New shared sessions use a separate HOME.

---

## Architecture & Code Map

The Go backend manages workspaces, multi-tenant SQLite event journals, sandboxing, and ACP agent lifecycles; the embedded Vue 3 workbench fetches initial history over HTTP and streams incremental updates over WebSocket.

```text
im-xiaoming/
├── cmd/
│   ├── im-xiaoming/        # Main HTTP/WS server & native-mcp stdio subcommand
│   └── acp-studio-agent/   # Lightweight mock ACP agent for integration tests
├── internal/
│   ├── kernel/
│   │   ├── actor/          # Turn scheduling, idempotent queue, streaming, whiteboard prompts, handoffs
│   │   ├── journal/        # Append-only SQLite WAL event store & snapshots
│   │   ├── projection/     # Monotonic state reducer & restart recovery
│   │   ├── workspace/      # Git tree/commit snapshots & file operations
│   │   ├── policy/         # Quota & permission gates
│   │   ├── sandbox/        # Linux bubblewrap (bwrap) isolation
│   │   ├── native/         # Session-scoped MCP tool bridge
│   │   ├── tenant/         # Multi-tenant isolation & safe env allowlists
│   │   └── workbench/      # Command dispatch & auto-archiving
│   ├── adapter/
│   │   ├── acp/            # ACP connection pool, process lifecycle, terminal, agent auth & relays
│   │   ├── docx/           # DOCX parsing & tracked-changes redline co-editing
│   │   ├── preview/        # Safe workspace artifact & web preview server
│   │   ├── pricing/        # Model pricing catalog & llmapiprices.xyz sync
│   │   ├── quota/          # Upstream provider quota polling
│   │   ├── pty/            # Sandboxed interactive terminal
│   │   └── sysmon/         # Host & container telemetry
│   ├── transport/          # HTTP API, WebSocket hub, uploads, auth cookies
│   └── webui/              # go:embed SPA handler
├── web/                    # Vue 3 + Pinia + Vite + TypeScript workbench
└── clients/
    ├── macos/              # Native Swift / AppKit / WKWebView client
    ├── android/            # Lightweight Android WebView client
    └── android-gecko/      # Android client powered by Mozilla GeckoView (MPL-2.0)
```

### Native Clients

All native clients connect to your self-hosted `im 小明` server and support switching server URLs at runtime:

- **macOS (`Swift` + `AppKit` + `WKWebView`)**: [`clients/macos/README.md`](clients/macos/README.md)
- **Android (`WebView`)**: [`clients/android/README.md`](clients/android/README.md)
- **Android GeckoView (`Firefox/NSS` engine)**: [`clients/android-gecko/README.md`](clients/android-gecko/README.md)

---

## Development & Testing

```bash
# Full build + frontend typecheck/tests + go vet + full Go test suite
./scripts/build.sh

# Targeted backend kernel race tests
./scripts/go.sh test -race -count=1 ./internal/kernel/actor ./internal/kernel/journal ./internal/kernel/projection

# Targeted frontend tests
(cd web && npm test -- src/stores src/kernel/projector.test.ts src/chrome/AmbientBackdrop.test.ts)
```

When adding new journal events, update [`internal/kernel/journal/event.go`](internal/kernel/journal/event.go), [`internal/kernel/projection/reducer.go`](internal/kernel/projection/reducer.go), and [`web/src/kernel/projector.ts`](web/src/kernel/projector.ts) together so initial hydration, live WebSocket streaming, and reconnect replay remain consistent.

---

## References & Credits

`im 小明` stands on the shoulders of excellent open-source projects and design research. Full license texts and dependency attributions are listed in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).

- **[Vibe Learning](https://github.com/Tasihi89/vibe-learning)** *(MIT)* — Inspired the interactive whiteboard's evidence-backed multimedia pedagogy and progressive *"draw-while-teaching"* SVG format (grounded in Mayer, Fiorella, Bisra, Dunlosky, and Ainsworth).
- **[T3 Code](https://github.com/pingdotgg/t3code)** *(MIT)* — Adapted provider authentication contracts (`browser`, `deviceCode`, `terminal`, `credentials`), flow lifecycle, credential binding, and ACP `authMethods` discovery.
- **[Agent Client Protocol](https://github.com/agentclientprotocol/agent-client-protocol) & [`coder/acp-go-sdk`](https://github.com/coder/acp-go-sdk)** *(Apache-2.0)* — Unified agent session, streaming, tool, and permission protocol.
- **[LobeHub Icons (`@lobehub/icons`)](https://github.com/lobehub/lobe-icons)** *(MIT)* — Agent SVG icons in [`web/src/assets/agent-icons/`](web/src/assets/agent-icons/ATTRIBUTION.md).
- **Typography (SIL OFL 1.1)** — Inter, JetBrains Mono, and Noto Sans CJK SC ([`LICENSE-OFL.txt`](web/src/assets/fonts/LICENSE-OFL.txt)).
- **Pricing Catalog** — Default snapshot and optional sync powered by [llmapiprices.xyz](https://llmapiprices.xyz).

---

## Community

This project links to and recognizes the **[LINUX DO](https://linux.do)** community — a sincere, friendly, united, and professional open-source and technology community.

---

## License

Copyright 2026 **OnRightPath** (<https://github.com/OnRightPath/im-xiaoming>).

Licensed under the **[PolyForm Noncommercial License 1.0.0](LICENSE)** (`PolyForm-Noncommercial-1.0.0`).

- **Permitted:** Personal use, study, research, noncommercial organizations, modification, derivative works, and noncommercial redistribution (with [`LICENSE`](LICENSE) and the `Required Notice:` line from [`NOTICE`](NOTICE) preserved).
- **Not Permitted without permission:** Commercial use. For commercial licensing inquiries, please contact the author via the repository.
- **Third-Party Components:** Embedded fonts, icons, dependencies, and referenced upstream modules retain their own respective licenses (see [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md)).
