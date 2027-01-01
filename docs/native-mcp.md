# 小明原生 MCP 与工具审批

桌面服务启动时会创建本地 Unix 套接字。普通 ACP 聊天通过 stdio 启动同一个小明程序的 `native-mcp` 子命令，传入会话凭据。无须配置网页端口、登录 Cookie 或手工添加 MCP 服务器。标题生成、探测和隔离 Agent 不接入宿主原生工具。服务端和前端需要一起更新，已有会话中的历史提示不会被删除。

## 可用能力

| 工具 | 范围 |
|---|---|
| `workspace_status`、`workspace_context` | 工作目录、宿主隔离、Git 和任务上下文。外部 Agent 的实际网络权限可能未知 |
| `whiteboard_guide` | 按 kind 获取教学规范。独立白板页使用 studio，返回 NDJSON 规范 |
| `whiteboard_render`、`whiteboard_update` | 在当前回复中追加白板或修订版。旧版本保留在日志中 |
| `agenda_list`、`agenda_create`、`agenda_update`、`agenda_delete` | 用户全部个人日程事项与提醒，支持优先级、标签、子事项和单次例外改期。修改、完成、重开和删除需提供最新版本号。编辑时自动保留已有非提醒自动化动作且脱敏返回，禁止经 `agenda_delete` 删除带非提醒动作或迁移任务 |
| `schedule_list`、`schedule_create`、`schedule_update`、`schedule_run`、`schedule_delete` | 本人当前工作区和当前 Agent 的独立对话任务。排除命令、复用会话和自动批准的任务。创建、更新使用五段 cron 与 IANA 时区，更新默认启用任务，可传 `enabled="false"` 暂停 |
| `scratch_list`、`scratch_create`、`scratch_update`、`scratch_delete` | 当前工作区的笔记 |
| `canvas_list`、`canvas_annotate`、`canvas_annotations`、`canvas_annotation_update`、`canvas_annotation_delete` | 列出当前工作区作品，查看、添加、编辑和删除批注 |
| `memory_recent`、`collaboration_peers` | 当前对话最近内容和可点名的同伴。委派沿用原有点名机制 |
| `remote_nodes`、`remote_exec`、`remote_task`、`remote_read`、`remote_write` | 管理员已配对电脑的节点查询、命令任务和受限大小文件读写。仅限管理员私聊；共享对话、隔离 Agent 和后台执行不可用。便携客户端默认要求本机逐项确认 |

日程、定时任务、随记和画布写入受宿主的工具权限约束。新建的定时任务不会自动批准交互请求，后台执行不能再创建任务。MCP 服务就绪仅表示宿主可用，第三方 Agent 还需要支持 ACP 传入的 stdio 工具。

## 白板讲解

AI 按需调用 `whiteboard_guide` 获取讲解规范，用 `whiteboard_render` 展示分步图解、结构图或交互实验。需要修订时调用 `whiteboard_update`。

工具目录来自 [native.Tools](../internal/kernel/native/tools.go)，由同一份定义生成 `tools/list` 与参数校验。宿主从当前回合确定用户、工作区和 Agent。自定义 MCP 不能替代已注册的同名原生服务。

## 工具审批

普通对话默认自动选择 ACP 的“允许本次”。仅提供永久允许时，需要本人通过审批卡明确选择。工作区、沙箱和工具策略仍各自生效。

日程的智能体动作默认关闭自动批准，需要审批时在日程中确认。勾选自动批准也只会自动选择“允许本次”。没有交互入口的旧定时任务在无法自动处理时取消请求。审批仅覆盖代理通过 ACP 提交的请求。

## 排查

在设置的内核页检查宿主沙箱和 MCP 状态。管理员默认直接运行，非管理员依赖 bwrap。宿主继承网络命名空间，外层执行环境可能另有限制。工具审批不会取消外部限制。