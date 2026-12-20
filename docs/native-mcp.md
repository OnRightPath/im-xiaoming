# 小明原生 MCP 与工具审批

桌面服务启动时会创建本地 Unix 套接字。普通 ACP 聊天通过 stdio 启动同一个小明程序的 `native-mcp` 子命令，传入会话凭据。无须配置网页端口、登录 Cookie 或手工添加 MCP 服务器。标题生成、探测和隔离 Agent 不接入宿主原生工具。服务端和前端需要一起更新，已有会话中的历史提示不会被删除。

## 可用能力

| 工具 | 范围 |
|---|---|
| `workspace_status`、`workspace_context` | 工作目录、宿主隔离、隐私状态、Git 和任务上下文。外部 Agent 的实际网络权限可能未知 |
| `knowledge_lookup` | 用 `query` 按知识点 ID、名称、学科或章节查内置课程。返回 `matches`，唯一命中且有联系时附一跳 `board` |
| `knowledge_list`、`knowledge_create`、`knowledge_update`、`knowledge_delete` | 当前工作区的个人知识点。先查询获取 revision，仅限当前普通对话写入。删除会撤回知识点并隐藏依赖它的关联，保留历史。内置课程只读 |
| `whiteboard_guide` | 按 kind 获取教学规范。独立白板页使用 studio，返回 NDJSON 规范 |
| `whiteboard_render`、`whiteboard_update` | 在当前回复中追加白板或修订版。旧版本保留在日志中 |
| `agenda_list`、`agenda_create`、`agenda_update`、`agenda_delete` | 当前工作区对话来源的个人事项和提醒。修改、完成、重新打开和删除需提供最新版本号。排除迁移任务和非提醒动作 |
| `schedule_list`、`schedule_create`、`schedule_update`、`schedule_run`、`schedule_delete` | 本人当前工作区和当前 Agent 的独立对话任务。排除命令、复用会话和自动批准的任务。创建、更新使用五段 cron 与 IANA 时区，更新默认启用任务，可传 `enabled="false"` 暂停 |
| `scratch_list`、`scratch_create`、`scratch_update`、`scratch_delete` | 当前工作区的笔记 |
| `canvas_list`、`canvas_annotate`、`canvas_annotations`、`canvas_annotation_update`、`canvas_annotation_delete` | 列出当前工作区作品，查看、添加、编辑和删除批注 |
| `memory_recent`、`collaboration_peers` | 当前对话最近内容和可点名的同伴。委派沿用原有点名机制 |

日程、定时任务、笔记和画布写入沿用当前对话的审批档位。新建的定时任务不会自动批准交互请求，后台执行不能再创建任务。隐私模式的 `privacy_exec` 使用独立令牌，交互式命令同样按当前档位审批。MCP 服务就绪仅表示宿主可用，第三方 Agent 还需要支持 ACP 传入的 stdio 工具。

## 白板讲解与图谱收录

1. AI 调用 `knowledge_lookup`，例如 `{"query":"反向传播"}`。若返回多个候选，使用选定的 `base:` 标识再查。课程目录与工作区私有数据分开，接口不读取个人记录、练习、历史版本或教师经验。
2. AI 按需调用 `whiteboard_guide`。即使从知识网络发起讲解，也先用具体例子演示关键一步。例如讲决策树时，让一个样本沿判断条件走到预测结果，再改一个条件验证。
3. 查询结果中的 `board` 供备课参考。需要辅助定位概念，或用户明确要求关系图时，可选取相关节点与边，将图谱 JSON 字符串作为 `whiteboard_render` 的 `body`，另传 `title` 与 `kind="graph"`。后续修订用 `whiteboard_update`。
4. 用户在白板选择「加入知识图谱」，核对后选择「确认更新」。对话里的白板、工具批准和图谱更新分别处理。`learn.graph` 仅供宿主界面使用，AI 不能提交 `confirmed`、恢复历史或授予教学权限。

工具目录来自 [native.Tools](../internal/kernel/native/tools.go)，由同一份定义生成 `tools/list` 与参数校验。宿主从当前回合确定用户、工作区和 Agent。自定义 MCP 不能替代已注册的同名原生服务。

## 选择审批档位

在输入框的模式菜单内选择。新对话默认自动审批，已有对话单独保存设置。切换至自动审批时，当前对话中仍在等待的工具请求也会继续处理。旧版手动确认映射为严格，旧版自动放行映射为自动。

| 档位 | 对 Agent 发来的 ACP 审批请求自动选择允许本次 |
|---|---|
| 自动 | 允许当前对话的工具请求，包括原生写入与隐私执行 |
| 严格 | 无 |
| 日常 | 位置明确的工作区普通文件读取、搜索 |
| 信任 | 日常范围加普通文件编辑 |

日常和信任档遇到缺失路径、越界、隐藏文件、已知密钥路径和命令等仍需审批。仅提供永久授权选项的请求需手动选择。档位依赖 Agent 上报的操作类型和路径，不拦截未经过 ACP 的进程内部行为。后台任务沿用各自的授权设置。

## 排查

在设置的内核页检查宿主沙箱和 MCP 状态。管理员默认直接运行，非管理员依赖 bwrap。宿主继承网络命名空间，外层执行环境可能另有限制。修改审批档位不会取消外部限制。若启用了隐私保护但 PrivacyFS 无法挂载，系统会提示文件访问无法脱敏。配置 `IM_XIAOMING_PRIVACY_FAIL_CLOSED=true` 时会阻止启动。
