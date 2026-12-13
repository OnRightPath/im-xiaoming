# Third-Party Notices & Attributions

`im 小明` builds upon and takes inspiration from the following open-source projects, assets, protocols, and libraries. All third-party components remain subject to their respective licenses and copyright notices.

---

## 1. Upstream Design References & Integrations

### Vibe Learning
- **Repository:** <https://github.com/Tasihi89/vibe-learning>
- **License:** MIT License
- **Attribution:** The interactive whiteboard pedagogy, step-by-step progressive SVG teaching format (`steps` / `draw` / `interactive`), and closed-book Feynman retell workflow in `web/src/kernel/whiteboardSpec.ts`, `web/src/stages/WhiteboardStage.vue`, and `internal/kernel/actor/whiteboard_prompt.go` reference Vibe Learning's evidence-backed multimedia teaching design and the underlying educational psychology literature (Richard E. Mayer, Logan Fiorella, Kiran Bisra, John Dunlosky, Shaaron Ainsworth).

### T3 Code
- **Repository:** <https://github.com/pingdotgg/t3code> (reference commit `107a69e1c25f77c1067ab2238645329a09bd63dc`)
- **License:** MIT License (Copyright Ping Labs / T3 Code contributors; trademarks and branding remain property of their respective owners)
- **Attribution:** The coding-agent provider authentication architecture—covering interaction contracts (`browser`, `deviceCode`, `terminal`, `credentials`), flow lifecycle & validation, credential binding, Codex CLI auth, and generic ACP `initialize.authMethods` discovery—in `internal/adapter/acp/agent_auth*.go` and `web/src/modals/settings/SettingsAgentAuth.vue` adapts the provider login design from T3 Code.

### PasteGuard
- **Repository:** <https://github.com/sgasser/pasteguard>
- **License:** Apache License 2.0
- **Attribution:** The optional local privacy-shielding NER sidecar (`/api/mask`, GLiNER multilingual detection) integrated in `internal/kernel/privacy/` interfaces with PasteGuard.

### Agent Client Protocol (ACP)
- **Specification & SDK:** <https://github.com/agentclientprotocol/agent-client-protocol>, <https://github.com/coder/acp-go-sdk>
- **License:** Apache License 2.0
- **Attribution:** Multi-agent session orchestration, streaming updates, tool calls, permission requests, and terminal callbacks are built on ACP.

### LLM API Prices
- **Source:** <https://llmapiprices.xyz>
- **Attribution:** Default model pricing catalog snapshot and optional remote pricing sync in `internal/adapter/pricing/sync.go` reference `llmapiprices.xyz`.

---

## 2. Bundled Visual & Typography Assets

### LobeHub Icons (`@lobehub/icons`)
- **Repository:** <https://github.com/lobehub/lobe-icons>
- **License:** MIT License
- **Location:** `web/src/assets/agent-icons/`
- **Note:** AI provider logos and brand marks depicted in the icons remain the trademarks of their respective owners and are used solely for identifying supported agent backends.

### Bundled Fonts (SIL Open Font License 1.1)
Full license text is included in [`web/src/assets/fonts/LICENSE-OFL.txt`](web/src/assets/fonts/LICENSE-OFL.txt).

| Font | Upstream | Copyright | License |
| --- | --- | --- | --- |
| Inter | <https://github.com/rsms/inter> | Copyright 2016 The Inter Project Authors | SIL OFL 1.1 |
| JetBrains Mono | <https://github.com/JetBrains/JetBrainsMono> | Copyright 2020 The JetBrains Mono Project Authors | SIL OFL 1.1 |
| Noto Sans CJK SC / Source Han Sans SC | <https://github.com/notofonts/noto-cjk> | Copyright 2014–2021 Adobe / Google | SIL OFL 1.1 |

---

## 3. Go Backend Dependencies (`go.mod`)

| Module | Version | License |
| --- | --- | --- |
| `github.com/coder/acp-go-sdk` | v0.13.5 | Apache-2.0 |
| `github.com/creack/pty` | v1.1.24 | MIT |
| `github.com/go-git/go-git/v5` | v5.19.2 | Apache-2.0 |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause |
| `github.com/gorilla/websocket` | v1.5.3 | BSD-2-Clause |
| `github.com/hanwen/go-fuse/v2` | v2.12.1 | BSD-3-Clause |
| `github.com/stretchr/testify` | v1.11.1 | MIT |
| `golang.org/x/crypto` | v0.54.0 | BSD-3-Clause |
| `modernc.org/sqlite` | v1.52.0 | BSD-3-Clause |

Optional runtime system tool: **Bubblewrap (`bwrap`)** (<https://github.com/containers/bubblewrap>, LGPL-2.0-or-later) for Linux namespace sandboxing.

---

## 4. Web Frontend Dependencies (`web/package.json`)

| Package | License | Repository |
| --- | --- | --- |
| `vue` | MIT | <https://github.com/vuejs/core> |
| `pinia` | MIT | <https://github.com/vuejs/pinia> |
| `@xterm/xterm` & `@xterm/addon-fit` | MIT | <https://github.com/xtermjs/xterm.js> |
| `docx-preview` | Apache-2.0 | <https://github.com/VolodymyrBaydalka/docxjs> |
| `dompurify` | MPL-2.0 OR Apache-2.0 | <https://github.com/cure53/DOMPurify> |
| `highlight.js` | BSD-3-Clause | <https://github.com/highlightjs/highlight.js> |
| `katex` | MIT | <https://github.com/KaTeX/KaTeX> |
| `lucide-vue-next` | ISC | <https://github.com/lucide-icons/lucide> |
| `marked` | MIT | <https://github.com/markedjs/marked> |
| `pdfjs-dist` | Apache-2.0 | <https://github.com/mozilla/pdf.js> |
| `xlsx` | Apache-2.0 | <https://github.com/SheetJS/sheetjs> |

Development tooling (`vite`, `vitest`, `typescript`, `vue-tsc`, `@vitejs/plugin-vue`, `@vue/test-utils`, `jsdom`) are licensed under MIT / Apache-2.0.

---

## 5. Native Client Dependencies

| Component | Client | License |
| --- | --- | --- |
| Mozilla GeckoView (`org.mozilla.geckoview:geckoview-arm64-v8a`) | `clients/android-gecko` | MPL-2.0 |
| AndroidX (`appcompat`, `core`, `activity`) & Material Components for Android | `clients/android`, `clients/android-gecko` | Apache-2.0 |
