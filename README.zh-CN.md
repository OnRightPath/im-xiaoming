<p align="center">
  <img src="docs/images/icon.png" alt="im 小明 图标" width="88" />
</p>

<h1 align="center">im 小明</h1>

<p align="center">
  <strong>对人类友好的 AI 工作台 · 对话中枢 + 多分支工作面</strong><br />
  单二进制 Go 服务端 · Vue 3 液态玻璃工作台 · 原生 macOS / Android 客户端 · 多代理 ACP 协作
</p>

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-PolyForm_Noncommercial_1.0.0-blue.svg" alt="License: PolyForm Noncommercial 1.0.0" /></a>
  <img src="https://img.shields.io/badge/Go-1.25+-00ADD8.svg" alt="Go 1.25+" />
  <img src="https://img.shields.io/badge/Vue-3.5-4FC08D.svg" alt="Vue 3.5" />
  <img src="https://img.shields.io/badge/Protocol-ACP-6366F1.svg" alt="Agent Client Protocol" />
  <a href="https://linux.do"><img src="https://img.shields.io/badge/Community-LINUX%20DO-1C1C1E.svg" alt="LINUX DO 社区" /></a>
</p>

<p align="center">
  <img src="docs/images/hero-cover.jpg" alt="im 小明 封面" width="100%" />
</p>

---

## 项目简介

**im 小明** 把本地与命令行里的各类 Coding / 推理代理，组织成一套克制、顺手、可跨设备协同的个人与团队 AI 工作台。**对话**是交互中心，用户可按需展开白板、画布、随记和日程。

- **对话中枢与多代理协作** — 基于 Agent Client Protocol（ACP）接入真实代理（`Antigravity`、`OpenAI Codex`、`Kimi Code`、`Claude Code`、`Pi Agent`、`OpenCode` 及自定义 ACP 代理）。支持在同一会话中 `@代理` 点名协作、无缝热切换代理、幂等排队（`clientId`）、行内工具权限审批与结构化提问。
- **交互式白板讲解** — 划选任意没看懂的段落，或直接发起提问，即可触发「边讲边画」分步 SVG 图解（`steps` / `draw`）、无外网沙箱交互仿真实验台（`interactive`）。
- **所见即精修画板与「指点」** — 在对话旁直接打开 Markdown、代码、Word 文档（`.docx` 支持修订红线协同编辑）、PDF、电子表格、HTML 实时预览、Git 变更、媒体文件或沙箱终端。划选文字或点击页面元素（「指点」）即可下达精准修改指令，并通过原地红绿 Diff 验收。可写文本打开后即可输入，Markdown 可切换预览，CSV 和 TSV 可切换源码编辑。PDF、媒体和二进制表格提供预览，网页可指点元素。
- **随记** — 由持久化事件日志驱动的非线性灵感收件箱，随时记下念头并一键带回当前对话。
- **[日程](docs/agenda-architecture.md)** — 管理待办、会议和长期跟进。在对话中输入 `/日程 明天下午三点提醒我开会` 会打开个人日程预览，核对时间、提醒后点添加才创建。改期时，相对提醒和准备动作随之调整。运行结果和审批留在日程里。
- **事件溯源内核、沙箱隔离与原生 MCP** — 每租户独立追加式 SQLite WAL 事件日志（单调 `lastSeq` 断线续传 + 无锁 gzip 快照）、自动 Git 工作区快照（`refs/im-xiaoming/snapshots`）、Linux `bwrap` 命名空间沙箱、应用内 Coding Agent 登录与中转配置管理，以及按会话授权的原生 MCP 工具。

---

### AI 如何使用小明

普通对话由宿主接入 [小明原生 MCP](docs/native-mcp.md)，按需查工作区和白板规范，使用随记、画布、协作与定时任务。

## 界面预览

<table>
  <tr>
    <td width="50%">
      <img src="docs/images/dialogue-day.jpg" alt="日间模式多代理对话协作" width="100%" />
      <p align="center"><sub><b>对话中枢（日景）</b> — 钛冰川液态玻璃视觉与多代理 <code>@点名</code> 协同</sub></p>
    </td>
    <td width="50%">
      <img src="docs/images/whiteboard.jpg" alt="交互式白板边讲边画" width="100%" />
      <p align="center"><sub><b>交互白板讲解</b> — 分步「边讲边画」SVG 图解</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/images/canvas-pointing.jpg" alt="实时网页预览与指点修改" width="100%" />
      <p align="center"><sub><b>实时画板与「指点」（夜景）</b> — 直接点选渲染元素下达精准改动</sub></p>
    </td>
    <td width="50%">
      <img src="docs/images/canvas-diff.jpg" alt="原地红绿差异验收" width="100%" />
      <p align="center"><sub><b>所见即精修</b> — 原地红绿 Diff 审阅与一键绿色验收</sub></p>
    </td>
  </tr>
</table>

<details>
<summary>更多截图（夜景星图与关注队列 / 分屏实时预览）</summary>
<br />
<table>
  <tr>
    <td width="50%">
      <img src="docs/images/dialogue-night.jpg" alt="夜景星图与待验收队列" width="100%" />
      <p align="center"><sub><b>夜景与关注队列</b> — 后台运行任务与待验收会话一目了然</sub></p>
    </td>
    <td width="50%">
      <img src="docs/images/workspace-dark.jpg" alt="深色分屏对话与实时预览" width="100%" />
      <p align="center"><sub><b>分屏工作台</b> — 对话区与交互网页产物实时同屏</sub></p>
    </td>
  </tr>
</table>
</details>

---

## 快速开始

### 环境要求

- **Go** `1.25+`（与 [`go.mod`](go.mod) 一致）
- **Node.js** `20+` 与 **npm**
- **Git**（用于自动工作区快照）
- *（可选，Linux）* **`bwrap`**（`bubblewrap`），用于操作系统级命名空间沙箱隔离
- *（可选）* 宿主机上已安装一个或多个支持 ACP 的代理 CLI（启动时自动发现，也可在 **设置 → ACP 代理** 中手动配置）。

### 编译与运行

```bash
git clone https://github.com/OnRightPath/im-xiaoming.git
cd im-xiaoming

# 1. 安装前端依赖
(cd web && npm ci)

# 2. 执行完整构建（前端类型检查、单测、打包内嵌、go vet、Go 单测与二进制生成）
./scripts/build.sh

# 3. 启动服务（默认监听 http://127.0.0.1:20204）
./bin/im-xiaoming
```

首次启动时，若未设置 `IM_XIAOMING_ADMIN_PASS`，程序会自动生成高强度随机管理员密码并在启动日志中打印一次（默认管理员用户名为 `admin`）。

也可以显式指定监听地址、数据目录和初始管理员密码：

```bash
IM_XIAOMING_ADMIN_USER=admin \
IM_XIAOMING_ADMIN_PASS="请替换为你的密码" \
./bin/im-xiaoming --host 127.0.0.1 --port 20204 --data-dir ~/.im-xiaoming
```

### 创建 ACP 代理

在「设置 → ACP 代理 → 新建代理」选择代理类型和连接方式。名称、ID 和启动命令自动填写。需要自定义命令、参数或环境变量时，展开「高级设置」。创建不会覆盖同名 ID 的代理。

- **Claude** 可选本机账号或已保存的 Claude 中转。中转请填写 HTTPS 域名，客户端会补上消息接口路径。更换中转请编辑代理，更新密钥会影响引用此中转的所有代理。
- **Codex** 创建时选择中转会初始化独立账号目录。后续在账号面板切换连接，原有账号配置不变。
- **隔离沙箱** 只显示与代理匹配的已部署环境。多个代理可以共用同一环境。先在隔离环境中允许中转域名，再为代理选择中转。隔离代理和通过已保存中转创建的代理默认仅管理员可用。连接测试只检查 ACP 启动和握手。

### 隔离 ACP 代理

[按需 KVM 隔离](docs/kvm-isolation.md)需单独[部署客机和 Runner v3](deploy/isolated/kvm/README.md)。管理员可按对话授权 VirtioFS 直写或独立 Git 工作树。直写会立即修改宿主文件，忽略文件也能被改动，快照不保证能恢复它们。下文介绍默认的容器副本方案。

管理员在数据目录的 `isolated-agents.json` 注册隔离环境。每轮使用一次性容器，不挂载宿主项目、终端、MCP 或 Docker 套接字。代理失效时停止。自动标题由完成本轮的隔离代理在空副本中生成，只读取该轮获准的问答。

排队、编辑和重新生成时，如果隔离代理变了，或消息会在隔离代理和普通代理之间转投，系统会停止发送。升级时按入队日志恢复旧消息，无法确认原收件人的点名需重新发送。请分开发送给普通代理和隔离代理。隔离问答可在本地搜索，不进入云端语义索引或普通代理的历史。

- **发送前**，审批卡显示运行位置、镜像摘要和实际允许的域名。默认不带文件和历史。可逐项选文件，并单独选择是否附带该代理最近 6 轮已批准的对话。Git 项目只列出跟踪文件和画布已接受的新增文件。敏感内容扫描不能识别所有组织信息，选中项目指令文件时请留意其内容。
- **审批后**，重新核对所选文件、工作区、镜像、启动配置和凭据。发生变化时停止，需要重新发起。Claude 使用 `ANTHROPIC_API_KEY` 时，长期密钥留在宿主。容器只拿本轮令牌，通过回环 SOCKS5 访问所选中转或 `api.anthropic.com` 的消息和令牌计数接口。其他代理使用自定义密钥时，容器内脚本可以读取该密钥。
- **写回时**，在画布检查并接受差异。逐文件原子替换，批次失败时尝试撤销，遇到外部改动时保留冲突。中断后可在画布恢复。审阅和回滚时限为 24 小时。普通容器共享宿主内核，服务商也能关联账号和出口。需要独立内核时，请用受信任的独立虚拟机作为 SSH 运行位置。

#### 安装和升级

在运行 Docker 的机器上准备包含 Node.js 和 `/usr/local/bin/claude` 的可信基础镜像 `local/claude-work:latest`。使用 Claude 密钥代发前必须更新容器内的 `im-runner` 到协议 v2。旧版会拒绝该请求。

```bash
CGO_ENABLED=0 GOOS=linux ./scripts/go.sh build -trimpath -o deploy/isolated/im-runner ./cmd/im-runner
docker build -t local/im-claude:1.2.0 deploy/isolated
```

首次安装时，将[配置示例](deploy/isolated/isolated-agents.example.json)复制到数据目录，权限设为 `0600`。已有配置请保留，在「设置 → ACP 代理」更新镜像、回环代理和运行位置。通过代理列表的登录入口单独保存密钥。停用选项仅保存在 `paused` 中，保存环境变更会关闭引用该环境的代理会话。增删部署清单中的环境后需重启服务，使用已有环境创建代理无需重启。

---

## 常用环境变量

所有配置均可选，命令行参数 `--host`、`--port`、`--data-dir`、`--web-dist`、`--studio-agent` 优先级高于环境变量：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `IM_XIAOMING_HOST` | `127.0.0.1` | 绑定监听地址 |
| `IM_XIAOMING_PORT` | `20204` | HTTP / WebSocket 服务端口 |
| `IM_XIAOMING_DATA_DIR` | `~/.im-xiaoming` | 控制库、租户事件日志与快照目录 |
| `IM_XIAOMING_WORKSPACES` | `<DATA_DIR>/workspaces` | 租户默认工作区根目录 |
| `IM_XIAOMING_ADMIN_USER` | `admin` | 初始管理员用户名 |
| `IM_XIAOMING_ADMIN_PASS` | *（首次随机生成）* | 初始管理员密码 |
| `IM_XIAOMING_COOKIE_SECURE` | `false` | 经 HTTPS 反向代理部署时设为 `true` |
| `IM_XIAOMING_ALLOWED_ORIGINS` | *（同源）* | 额外允许的 WebSocket / CORS 源（逗号分隔） |
| `IM_XIAOMING_SANDBOX` | `auto` | Linux `bwrap` 沙箱策略：`auto` \| `strict` \| `disabled` |
| `IM_XIAOMING_NON_ADMIN_AUTH_POLICY` | `isolated` | 非管理员代理凭据隔离策略：`isolated` \| `shared-ro` |

使用 `shared-ro` 时，宿主 CLI 负责共享 OAuth 账号的续期。小明向成员的独立运行目录同步访问令牌，移除已识别的刷新令牌。静态 API Key 仍会共享，请仅对可信成员启用。需要各自登录时选择 `isolated`。

**Codex 升级提示**　之前依赖终端 `~/.codex` 登录的管理员，升级后请在小明内登录一次。默认账号的凭据保存在 `<DATA_DIR>/agent-auth/codex/default`。小明首次使用时导入配置和静态 API Key，保留原有会话历史、`AGENTS.md` 和 SQLite 路径，跳过终端的 OAuth 凭据。已配置的独立账号继续使用原目录，请勿与终端或 IDE 共用。`isolated` 成员的个人凭据在首次使用时迁至 `<DATA_DIR>/agent-auth/codex/user-<ID>`，配额缓存按用户隔离。

小明按账号加跨进程锁，统一负责 Codex 续期。上次刷新满 7 天或距离过期不足 65 分钟时尝试续期。已知有效期的短期令牌最多提前半个有效期刷新。对话、标题、顺带问和配额查询都拿不到可用的刷新令牌。配额查询使用服务端私有目录。长对话中凭据变化后，下一轮会启动新进程。小明不会自动重发失败的请求。若刷新凭据已被撤销，请在小明内重新登录。

升级后，若 Kimi 已拒绝旧凭据，请管理员在宿主机重新登录一次。其他 CLI 若无法在配额查询或会话初始化时续期，需要在宿主端更新登录态。旧版成员目录保留原样，新共享会话使用单独的 HOME。

---

## 原生客户端

所有原生客户端均复用同一套 Web 工作台，并支持在应用内切换自建服务端地址：

- **macOS 客户端（Swift / AppKit / WKWebView）**：[`clients/macos/README.md`](clients/macos/README.md)
- **Android 极简客户端（系统 WebView）**：[`clients/android/README.md`](clients/android/README.md)
- **Android GeckoView 客户端（独立 Firefox / NSS 内核）**：[`clients/android-gecko/README.md`](clients/android-gecko/README.md)

---

## 架构入口与会话一致性

Go 服务管理工作区、会话和代理执行，Vue 工作台通过 HTTP 获取历史记录，通过 WebSocket 接收增量事件。

### 按问题定位代码

| 问题 | 入口 |
| --- | --- |
| 排队、取消、切换代理 | [调度](internal/kernel/actor/runtime.go) · [队列](internal/kernel/actor/thread_queue.go) · [上下文](internal/kernel/actor/turn_prompt.go) |
| 回复内容、工具调用、用量 | [流式处理](internal/kernel/actor/turn_stream.go) · [回合写入](internal/kernel/actor/turn_journal.go) |
| ACP 连接、执行与登录 | [连接池](internal/adapter/acp/adapter.go) · [进程](internal/adapter/acp/process.go) · [连接](internal/adapter/acp/connection.go) · [执行](internal/adapter/acp/run_turn.go) · [认证](internal/adapter/acp/agent_auth.go) · [终端](internal/adapter/acp/terminal.go) |
| 历史记录与实时同步 | [历史合并](web/src/stores/threadHistory.ts) · [增量缓冲](web/src/stores/streamDeltas.ts) · [同步测试](web/src/stores/threadSync.test.ts) |
| 交互白板与画板指点 | [白板规范](web/src/kernel/whiteboardSpec.ts) · [白板视图](web/src/stages/WhiteboardStage.vue) · [指点系统](web/src/pointing/usePointing.ts) |
| 对话背景与光效 | [动画调度](web/src/chrome/AmbientBackdrop.vue) · [日景](web/src/chrome/ambient/DayScene.vue) · [夜景](web/src/chrome/ambient/NightScene.vue) |

### 会话一致性约束

- 同一用户重试同一条 `thread.send` 时复用 `clientId`。服务端在日志中保留首次提交回执，重复请求返回 `duplicate: true`，不会再次执行、插队或中断当前任务。
- 本人执行时，`turn.completed` 和 `usage.recorded` 在同一事务内提交。共享执行时，项目所有者的完成记录与待补记用量同时提交。发起人的用量按所有者和回合去重，写入失败时定期及重启后重试，不重跑代理。
- 全局事件序号 `lastSeq` 控制断线续传，`hydratedSeqByThread` 仅表示单个会话的历史覆盖位置。新增事件时需同步更新 [`internal/kernel/journal/event.go`](internal/kernel/journal/event.go)、[`internal/kernel/projection/reducer.go`](internal/kernel/projection/reducer.go) 与 [`web/src/kernel/projector.ts`](web/src/kernel/projector.ts)。

### 本地定向验证

```bash
./scripts/go.sh test -race -count=1 ./internal/kernel/actor ./internal/kernel/journal ./internal/kernel/projection
(cd web && npm test -- src/stores src/kernel/projector.test.ts src/chrome/AmbientBackdrop.test.ts)
```

---

## 引用与致谢

本项目在研发过程中参考、复用了以下优秀的开源项目、资源与协议，完整的第三方协议与归属清单见 [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md)：

- **[Vibe Learning](https://github.com/Tasihi89/vibe-learning)** *（MIT）* — 交互白板的教学法设计、「边讲边画」分步 SVG 图解规范均参考自 Vibe Learning 及其背后的多媒体学习研究（Mayer、Fiorella、Bisra、Dunlosky、Ainsworth）。
- **[T3 Code](https://github.com/pingdotgg/t3code)** *（MIT）* — 应用内 Coding Agent 登录流程沿用并适配了 T3 Code 的认证交互契约（`browser` / `deviceCode` / `terminal` / `credentials`）、凭据绑定与通用 ACP `authMethods` 探测设计。
- **[Agent Client Protocol](https://github.com/agentclientprotocol/agent-client-protocol) 与 [`coder/acp-go-sdk`](https://github.com/coder/acp-go-sdk)** *（Apache-2.0）* — 统一代理会话、流式事件、工具调用与权限回调协议。
- **[LobeHub Icons (`@lobehub/icons`)](https://github.com/lobehub/lobe-icons)** *（MIT）* — 内置代理 SVG 图标来源（见 [`web/src/assets/agent-icons/ATTRIBUTION.md`](web/src/assets/agent-icons/ATTRIBUTION.md)）。
- **开源字体（SIL OFL 1.1）** — Inter、JetBrains Mono 与 Noto Sans CJK SC（见 [`LICENSE-OFL.txt`](web/src/assets/fonts/LICENSE-OFL.txt)）。
- **模型定价数据** — 默认价格快照与可选同步源来自 [llmapiprices.xyz](https://llmapiprices.xyz)。

---

## 社区

本项目已链接并认可 **[LINUX DO](https://linux.do)** 社区——真诚、友善、团结、专业的开源与技术交流社区。

---

## 开源协议

Copyright 2026 **OnRightPath**（<https://github.com/OnRightPath/im-xiaoming>）。

本项目采用 **[PolyForm Noncommercial License 1.0.0](LICENSE)**（`PolyForm-Noncommercial-1.0.0`）发布：

- **允许**：个人使用、学习研究、非营利/科研/教育机构使用，以及在**非商业用途**下自由修改、二次创作与再分发（再分发时须保留 [`LICENSE`](LICENSE) 及 [`NOTICE`](NOTICE) 中的 `Required Notice:` 声明）。
- **禁止未经授权的商业用途**：如需商业授权，请通过仓库联系作者。
- **第三方组件**：内嵌字体、图标、依赖库及参考的上游模块仍遵循各自原有开源协议，详见 [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md)。
