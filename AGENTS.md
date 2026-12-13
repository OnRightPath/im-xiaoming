# `im 小明` — Dialogue-Hub & Multi-Spoke AI Workbench

## First-Principles Architecture
1. **Journal + Snapshot Kernel**: Per-tenant append-only SQLite WAL event log with monotonic `seq`, lock-free gzip checkpoints, Git Snapshot Workspace (`refs/im-xiaoming/snapshots`), PolicyGate, Linux `bwrap` Sandbox, Privacy Guard / PrivacyFS / `privacy_exec` MCP.
2. **Dialogue as Protagonist Hub + 3 Natural Spokes**:
   - **Dialogue (`thread/`)**: Always the origin hub, execution bus, and auto-sliding approval companion (`PermissionCard` + `AskQuestionCard`).
   - **Whiteboard (`stages/WhiteboardStage.vue`)**: Triggered from confusion (select text → cognitive mental models, interactive sandbox, closed-book Feynman retell).
   - **Canvas (`surfaces/` + `pointing/`)**: Triggered on opening any file/web artifact (**instant editing, zero mode button**), featuring visual proofread symbols (`✂ / ⚡✂ / →← / ←→ / ✎ / ✦ / 📌`), live execution pulse, in-place red/green diff, and green-check acceptance.
   - **Scratchpad (`stages/ScratchStage.vue`)**: Non-linear inspiration inbox backed by durable `scratch.*` journal events, decoupled from entry triggers.
3. **Lossless Optical & Native-Client Preservation**: Titanium Glacier Liquid Glass token & refraction-sweep system + macOS/Android WebView/Gecko DOM/CSS contracts.
