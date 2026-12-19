# 小明原生 MCP 与工具审批

桌面服务启动时会创建本地 Unix 套接字。普通 ACP 聊天通过 stdio 启动同一个小明程序的 `native-mcp` 子命令，传入会话凭据。无须配置网页端口、登录 Cookie 或手工添加 MCP 服务器。标题生成、探测和隔离 Agent 不接入宿主原生工具。服务端和前端需要一起更新，已有会话中的历史提示不会被删除。

## 可用能力

| 工具 | 范围 |
|---|---|
| `workspace_status`、`workspace_context` | 工作目录、宿主隔离、隐私状态、Git 和任务上下文。外部 Agent 的实际网络权限可能未知 |
| `whiteboard_guide` | 按 kind 获取教学规范。独立白板页使用 studio，返回 NDJSON 规范 |
| `whiteboard_render`、`whiteboard_update` | 在当前回复中追加白板或修订版。旧版本保留在日志中 |
| `schedule_list`、`schedule_create`、`schedule_update`、`schedule_run`、`schedule_delete` | 本人当前工作区和当前 Agent 的独立对话任务。排除命令、复用会话和自动批准的任务。创建、更新使用五段 cron 与 IANA 时区，更新会启用任务 |
| `scratch_list`、`scratch_create` | 当前工作区的笔记 |
| `canvas_list`、`canvas_annotate` | 列出当前工作区作品并添加批注 |
| `memory_recent`、`collaboration_peers` | 当前对话最近内容和可点名的同伴。委派沿用原有点名机制 |

定时任务、笔记和画布写入需要单次批准。新建的定时任务不会自动批准交互请求，后台执行不能再创建任务。隐私模式的 `privacy_exec` 使用独立令牌，交互式命令需要单次批准。MCP 服务就绪仅表示宿主可用，第三方 Agent 还需要支持 ACP 传入的 stdio 工具。

## 选择审批档位

在输入框的模式菜单内选择。未开启对话时设置本机当前工作区的新对话默认值，已有对话的选择单独写入日志，从下一轮生效。切换工作区或 Agent 时恢复严格审批。旧版手动确认映射为严格，旧版自动放行映射为信任。

| 档位 | 对 Agent 发来的 ACP 审批请求自动选择允许本次 |
|---|---|
| 严格 | 无 |
| 日常 | 位置明确的工作区普通文件读取、搜索 |
| 信任 | 日常范围加普通文件编辑 |

缺失路径、越界、隐藏文件、已知密钥路径和命令等仍需审批。仅提供永久授权选项的请求需手动选择。档位依赖 Agent 上报的操作类型和路径，不拦截未经过 ACP 的进程内部行为。后台任务沿用各自的授权设置。

## 排查

在设置的内核页检查宿主沙箱和 MCP 状态。管理员默认直接运行，非管理员依赖 bwrap。宿主继承网络命名空间，外层执行环境可能另有限制。修改审批档位不会取消外部限制。若启用了隐私保护但 PrivacyFS 无法挂载，系统会提示文件访问无法脱敏。配置 `IM_XIAOMING_PRIVACY_FAIL_CLOSED=true` 时会阻止启动。
