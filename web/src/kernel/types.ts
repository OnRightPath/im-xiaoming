export interface User {
  id: number
  username: string
  displayName: string
  role: 'admin' | 'user' | string
  disabled: boolean
  workspaceRoot: string
  skillsRoot: string
  allowedAgents: string[]
  allowedModels?: string[]
  quotaLimit2h: number
  quotaLimitDay: number
  privacyEnabled?: boolean
}

export interface Agent {
  id: string
  name: string
  backend: string
  command?: string
  args?: string[]
  envKeys?: string[]
  icon?: string
  specialty?: string
  defaultModel?: string
  defaultEffort?: string
  models?: string[]
  systemPrompt?: string
  enabled: boolean
  builtin?: boolean
  adminOnly?: boolean
  sortOrder?: number
  authState?: string
  authDetail?: string
  canManageAuth?: boolean
  commandFound?: boolean
  activeConns?: number
  inFlightConns?: number
  lastError?: string
  hasIsolatedHome?: boolean
}

export interface ProviderTemplate {
  id: string
  name: string
  icon: string
  specialty: string
  defaultCommand: string
  defaultArgs: string[]
  defaultEffort: string
  supportsRelay?: boolean
  supportsQuota?: boolean
  supportsIsolatedHome?: boolean
  hint?: string
}

export interface DiscoveredAgent {
  id: string
  name: string
  backend: string
  command: string
  args: string[]
  env?: Record<string, string>
  icon: string
  specialty: string
  defaultEffort: string
  alreadyRegistered: boolean
  existingAgentId?: string
}

export interface AgentTestResult {
  ok: boolean
  commandFound: boolean
  resolvedCommand?: string
  reachable: boolean
  authRequired?: boolean
  latencyMs: number
  protocolVersion?: number
  agentName?: string
  agentVersion?: string
  supportsLoadSession?: boolean
  supportsMcpHttp?: boolean
  supportsMcpSse?: boolean
  authMethods?: { id: string; name: string }[]
  modes?: OptionChoice[]
  models?: OptionChoice[]
  efforts?: OptionChoice[]
  commands?: SlashCommand[]
  stderr?: string
  error?: string
}

export interface MCPServer {
  id: string
  name: string
  transport: 'stdio' | 'http' | 'sse' | string
  command?: string
  args?: string[]
  url?: string
  headerKeys?: string[]
  envKeys?: string[]
  enabled: boolean
  applyToAll: boolean
  agentIds?: string[]
}

export interface IsolatedProfile {
  id: string
  name: string
  image: string
  command: string[]
  ssh?: string
  socks?: string
  hosts?: string[]
  credential?: string
  paused?: Pick<IsolatedProfile, 'ssh' | 'socks' | 'hosts' | 'credential'>
}

export interface WorkspaceView {
  id: string
  name: string
  path: string
  archived?: boolean
  createdAt: string
}

export interface QueueItem {
  isolatedTargets?: string[]
  id: string
  content: string
}

export interface OptionChoice {
  value: string
  name: string
  description?: string
}

export interface ConfigOption {
  id: string
  name: string
  category?: string
  currentValue: string
  options: OptionChoice[]
}

export interface SlashCommand {
  name: string
  description?: string
  inputHint?: string
}

export interface AgentMeta {
  agentId: string
  currentMode?: string
  modes?: OptionChoice[]
  configOptions?: ConfigOption[]
  commands?: SlashCommand[]
}

export interface ThreadView {
  id: string
  workspaceId: string
  title: string
  kind: 'direct' | 'group' | string
  agentId: string
  acpSessionId?: string
  acpSessions?: Record<string, string>
  mode?: string
  model: string
  fastMode?: "on" | "off" | ""
  thinkingEffort: string
  autoApprove: boolean
  pinned: boolean
  archived: boolean
  groupMode?: 'host' | 'free' | string
  groupHostId?: string
  groupMembers?: string[]
  parentThreadId?: string
  forkedFromTurnId?: string
  running: boolean
  lastCompletedSeq?: number
  lastCompletedAt?: string
  lastCompletedStatus?: 'done' | 'error' | 'cancelled' | string
  reviewedSeq?: number
  queue: QueueItem[]
  updatedAt: string
  createdAt: string
}

export interface ToolView {
  toolCallId: string
  parentToolCallId?: string
  title: string
  kind: string
  status: string
  actionContext?: {
    workdir?: string
    command?: string
    paths?: Array<{ path: string; write?: boolean; explicit?: boolean }>
  }
  rawInput?: unknown
  rawOutput?: unknown
  hasDetails?: boolean
}

export interface PlanStep {
  content: string
  priority?: string
  status: string
}

export interface PermissionOption {
  optionId: string
  name: string
  kind: string
}

export interface PermissionView {
  project?: { files: string[], history: boolean }
  requestId: string
  toolCallId?: string
  title: string
  kind?: string
  rawInput?: unknown
  options: PermissionOption[]
  status: 'pending' | 'approved' | 'denied' | 'cancelled' | string
  decision?: string
}

export interface AskOption {
  label: string
  description?: string
}

export interface AskCardItem {
  header: string
  multiSelect: boolean
  question: string
  options: AskOption[]
}

export interface SnapshotView {
  id: string
  workspaceId: string
  threadId?: string
  turnId?: string
  beforeOid: string
  afterOid: string
  branch?: string
  changedFiles: string[]
  changedFileCount?: number
  label: string
  createdAt: string
}

export interface TurnBlock {
  kind: 'thought' | 'text' | 'tool_group' | 'permission' | string
  text?: string
  omitted?: boolean
  toolCallIds?: string[]
  requestId?: string
}

export interface PatchReview {
  added?: string[]
  id: string
  digest: string
  status: 'pending' | 'applying' | 'applied' | 'reverting' | 'reverted' | 'rejected'
  count: number
  expires: string
  beforeOid?: string
  afterOid?: string
}

export interface TurnView {
  isolatedTargets?: string[]
  patch?: PatchReview
  id: string
  threadId: string
  role: 'user' | 'assistant' | string
  actorId: string
  actorName?: string
  content: string
  thinking?: string
  hasContent?: boolean
  hasThinking?: boolean
  thinkingOmitted?: boolean
  blocks?: TurnBlock[]
  tools?: ToolView[]
  background?: boolean
  plan?: PlanStep[]
  permissions?: PermissionView[]
  askCards?: AskCardItem[]
  snapshot?: SnapshotView
  recoveryForTurnId?: string
  status: 'streaming' | 'done' | 'paused' | 'blocked' | 'limited' | 'cancelled' | 'interrupted' | 'error' | string
  model?: string
  inputTokens?: number
  cachedReadTokens?: number
  tokensReported?: boolean
  costSource?: 'reported' | 'estimated' | 'unavailable'
  outputTokens?: number
  contextSize?: number
  contextUsed?: number
  costUsd?: number
  durationMs?: number
  createdAt: string
}

export interface ArtifactView {
  id: string
  workspaceId: string
  kind: 'file' | 'docx' | 'thread' | 'learn' | string
  title: string
  sourcePath?: string
  baselineContent?: string
  currentContent?: string
  updatedAt: string
}

export interface SideMessage {
  role: 'user' | 'assistant' | string
  actorId?: string
  content: string
  createdAt: string
}

export interface AnchorView {
  id: string
  artifactId: string
  kind: 'annotation' | 'quickask' | 'remark' | string
  status: 'open' | 'resolved' | 'accepted' | 'rejected' | string
  intent?: 'delete' | 'edit' | 'note' | string
  quote: string
  line?: number
  note?: string
  selector?: unknown
  snapshotId?: string
  messages: SideMessage[]
  updatedAt: string
}

export interface ScratchView {
  id: string
  workspaceId?: string
  title?: string
  content: string
  status: 'open' | 'promoted' | 'archived' | string
  sourceKind?: 'thread' | 'file' | 'whiteboard' | 'manual' | string
  sourceRef?: string
  tags?: string[]
  createdAt: string
  updatedAt: string
}

export interface LearnStep {
  id: string
  title: string
  summary: string
  svg?: string
}

export interface MentalModel {
  name: string
  explanation: string
  example?: string
}

export interface RetellAttempt {
  input: string
  feedback: string
  score: number
  createdAt: string
}

export interface LearnTopicView {
  id: string
  workspaceId: string
  artifactId?: string
  title: string
  sourceText: string
  whiteboardSvg: string
  steps: LearnStep[]
  mentalModels: MentalModel[]
  retellHistory: RetellAttempt[]
  masteryScore: number
  updatedAt: string
}

export interface UsageEntry {
  threadId: string
  actorId: string
  model: string
  inputTokens: number
  cachedReadTokens?: number
  tokensReported?: boolean
  costSource?: 'reported' | 'estimated' | 'unavailable'
  outputTokens: number
  costUsd: number
  durationMs: number
  ts: string
}

export interface UsageSummary {
  cost2hUsd: number
  costDailyUsd: number
  costTotalUsd: number
  tokensTotal: number
  unknownTokenTurns: number
  unpricedTurns: number
  unpriced2hTurns: number
  unpriced24hTurns: number
  turnsTotal: number
}

export interface JournalEvent {
  seq: number
  id: string
  kind: string
  workspaceId?: string
  threadId?: string
  turnId?: string
  actorId?: string
  payload: any
  ts: string
}

export type CanvasLens = 'files' | 'monitor' | 'diff' | 'terminal'

export interface HostCPUMetrics {
  totalPct: number
  userPct: number
  systemPct: number
  iowaitPct: number
  cores: number[]
}

export interface HostMemoryMetrics {
  totalBytes: number
  usedBytes: number
  availableBytes: number
  freeBytes: number
  cachedBytes: number
  buffersBytes: number
  cacheReclaimableBytes: number
  usedPct: number
  swapTotalBytes: number
  swapUsedBytes: number
  swapUsedPct: number
}

export interface HostNetIfaceMetric {
  name: string
  rxBytesPerSec: number
  txBytesPerSec: number
  totalRxBytes: number
  totalTxBytes: number
  physical: boolean
}

export interface HostNetworkMetrics {
  rxBytesPerSec: number
  txBytesPerSec: number
  totalRxBytes: number
  totalTxBytes: number
  interfaces: HostNetIfaceMetric[]
}

export interface HostDiskMountMetric {
  mount: string
  device: string
  fsType: string
  totalBytes: number
  usedBytes: number
  freeBytes: number
  usedPct: number
}

export interface HostDiskMetrics {
  readBytesPerSec: number
  writeBytesPerSec: number
  totalBytes: number
  usedBytes: number
  usedPct: number
  mounts: HostDiskMountMetric[]
}

export interface HostProcessMetrics {
  goRoutines: number
  memAllocBytes: number
  memSysBytes: number
}

export interface HostMetrics {
  timestamp: string
  hostname: string
  os: string
  kernel: string
  arch: string
  uptimeSec: number
  numCpu: number
  cpuModel: string
  load1: number
  load5: number
  load15: number
  procsRunning: number
  procsTotal: number
  cpu: HostCPUMetrics
  memory: HostMemoryMetrics
  network: HostNetworkMetrics
  disk: HostDiskMetrics
  process: HostProcessMetrics
}

export interface FileNode {
  name: string
  path: string
  isDir: boolean
  size: number
  modified: number
}

export interface BootstrapPayload {
  seq?: number
  workspaces?: WorkspaceView[]
  threads?: ThreadView[]
  artifacts?: ArtifactView[]
  anchors?: AnchorView[]
  scratches?: ScratchView[]
  learnTopics?: LearnTopicView[]
  snapshots?: SnapshotView[]
  usage?: UsageSummary
  recentUsage?: UsageEntry[]
}

export interface KernelInfo {
  version?: string
  architecture?: string
  tenantUserId?: number
  workspaceRoot?: string
  defaultProjectRoot?: string
  latestSeq?: number
  threadAutoArchiveDays?: number
  sandbox?: {
    mode?: string
    bwrapPath?: string
    bwrapAvailable?: boolean
    allowUnsandboxedNonAdmin?: boolean
  }
  privacy?: {
    enabled?: boolean
    serverEnabled?: boolean
    userEnabled?: boolean
    engine?: string
    mode?: string
    endpoint?: string
    persisted?: boolean
    healthy?: boolean
    circuitOpen?: boolean
    failClosed?: boolean
    activeVaults?: number
    maskedTurns?: number
    maskedEntities?: number
    fallbackTurns?: number
    error?: string
  }
  [key: string]: unknown
}

export interface AgentTurnPayload {
  agentId?: string
  model?: string
  thinkingEffort?: string
  prompt: string
  sessionMode?: 'new_thread' | 'reuse' | string
  threadId?: string
  autoApprove?: boolean
  keepRecentThreads?: number
}

export interface CommandPayload {
  mode?: 'shell' | 'workspace_snapshot' | string
  command?: string
  snapshotLabel?: string
  onFailureAgent?: boolean
  agentId?: string
}

export interface ScheduledJob {
  id: string
  userId: number
  name: string
  description: string
  enabled: boolean
  scheduleKind: 'cron' | 'interval' | 'once' | string
  cronExpr: string
  intervalSec: number
  runAt?: string
  timezone: string
  executorKind: 'agent_turn' | 'command' | string
  workspaceId: string
  payload: AgentTurnPayload | CommandPayload | Record<string, any>
  misfirePolicy: 'skip' | 'run_once' | string
  concurrencyPolicy: 'forbid' | 'allow' | string
  timeoutSec: number
  nextRunAt?: string
  lastRunAt?: string
  lastRunId?: string
  lastStatus?: string
  lastError?: string
  createdAt: string
  updatedAt: string
}

export interface ScheduledRun {
  id: string
  jobId: string
  userId: number
  triggerKind: 'scheduled' | 'manual' | string
  status: 'running' | 'succeeded' | 'failed' | 'cancelled' | 'skipped' | string
  threadId?: string
  startedAt: string
  finishedAt?: string
  durationMs: number
  exitCode?: number | null
  outputSummary: string
  errorText?: string
}
