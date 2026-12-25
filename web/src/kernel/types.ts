import type { AgendaState, AgendaFact, Event, FileMutation, JournalKind, QueueItem, SnapshotView, TextDelta, UserMessage } from './journal.generated'
export type { JournalKind, QueueItem, SnapshotView } from './journal.generated'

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
}

export interface RelayProfile {
  id: string
  name: string
  baseUrl: string
  keyMask: string
  hasKey: boolean
  provider: string
}

export interface Agent {
  relayId?: string
  sandboxId?: string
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
  sandboxIds?: string[]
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
  kvm?: { memoryMiB: number, projects: { id: string, root: string, trees?: string }[] }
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

export interface FamilyMember {
  id: number
  username: string
  displayName: string
  role: 'admin' | 'user' | string
}

export type ContactView = FamilyMember

export interface ContactRequestView {
  userId: number
  username: string
  displayName: string
  note: string
  createdAt: string
}

export interface ContactRequestedPayload {
  request: ContactRequestView
}

export interface ContactAcceptedPayload {
  contact: ContactView
  acceptedByUserId: number
}

export interface ContactRejectedPayload {
  userId: number
}

export interface ContactRemovedPayload {
  userId: number
  removedByUserId: number
  username?: string
  displayName?: string
}

export type SharePermission = 'view' | 'collaborate'
export type EffectivePermission = 'owner' | SharePermission

export interface ShareRecipient {
  userId: number
  username: string
  displayName: string
  permission: SharePermission
  viaWorkspace?: boolean
  includeExistingThreads?: boolean
}

export interface ShareSummaryView {
  status: 'idle' | 'generating' | 'ready' | 'error' | string
  summary: string
  highlights: string[]
  sourceSeq?: number
  editedByUser?: boolean
  generatedAt?: string
  updatedAt?: string
}

export interface OwnThreadShareMeta {
  isShared: boolean
  sharedWith: ShareRecipient[]
  summary?: ShareSummaryView
}

export interface OwnWorkspaceShareMeta {
  isShared: boolean
  canShare: boolean
  sharedWith: ShareRecipient[]
  summary?: ShareSummaryView
}

export interface OwnSharesPayload {
  threads: Record<string, OwnThreadShareMeta>
  workspaces: Record<string, OwnWorkspaceShareMeta>
}

export interface WorkspaceView {
  id: string
  name: string
  path: string
  archived?: boolean
  createdAt: string
  /** Optional shared-workspace metadata when hydrated from `bootstrap.shared`. */
  key?: string
  ownerUserId?: number
  ownerUsername?: string
  ownerName?: string
  sharePermission?: SharePermission
  isShared?: boolean
  canShare?: boolean
  sharedWith?: ShareRecipient[]
  summary?: ShareSummaryView
  threadOnlyShare?: boolean
}

export interface SharedWorkspaceView extends WorkspaceView {
  ownerUserId: number
  ownerUsername: string
  ownerName: string
  sharePermission: SharePermission
  isShared: true
  canShare: false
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
  refreshing?: boolean
  agentId: string
  currentMode?: string
  modes?: OptionChoice[]
  configOptions?: ConfigOption[]
  commands?: SlashCommand[]
}

export interface ThreadView {
  pendingWrite?: string
  guestPhase?: string
  writeNotice?: string
  directory?: { id: string, agent: string, share: string, tree?: string, history?: boolean } | null
  scheduledJobId?: string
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
  permissionProfile?: 'strict' | 'daily' | 'trusted' | 'auto'
  autoApprove: boolean
  pinned: boolean
  archived: boolean
  groupMode?: 'host' | 'free' | string
  groupHostId?: string
  groupMembers?: string[]
  parentThreadId?: string
  forkedFromTurnId?: string
  createdSeq?: number
  createdByUserId?: number
  running: boolean
  lastCompletedSeq?: number
  lastCompletedAt?: string
  lastCompletedStatus?: 'done' | 'error' | 'cancelled' | string
  reviewedSeq?: number
  queue: QueueItem[]
  updatedAt: string
  createdAt: string
  /** Shared-thread fields populated for recipients (and optionally owners). */
  ownerUserId?: number
  ownerUsername?: string
  ownerName?: string
  workspaceName?: string
  sharePermission?: SharePermission
  shareSource?: 'thread' | 'workspace' | string
  isShared?: boolean
  sharedWith?: ShareRecipient[]
  summary?: ShareSummaryView
}

export interface SharedThreadView extends ThreadView {
  ownerUserId: number
  ownerUsername: string
  ownerName: string
  workspaceName?: string
  sharePermission: SharePermission
  shareSource: 'thread' | 'workspace' | string
  isShared: true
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
  triggeredByUserId?: number
  triggeredByName?: string
  resolvedByUserId?: number
  resolvedByName?: string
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
  accessId?: string
  isolatedUserTurn?: string
  isolatedTargets?: string[]
  patch?: PatchReview
  id: string
  threadId: string
  role: 'user' | 'assistant' | string
  actorId: string
  actorName?: string
  senderUserId?: number
  senderUsername?: string
  senderName?: string
  humanOnly?: boolean
  triggeredByUserId?: number
  triggeredByName?: string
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
  unrated?: boolean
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

type TurnEnd = Partial<TurnView> & { error?: string, startFailed?: boolean }
type ThreadChange = Partial<ThreadView> & { finishedWrite?: string, recoveringWrite?: string, reason?: string, acpSessionAgentId?: string, autoArchived?: boolean, preserveUpdatedAt?: boolean }

interface EventPayload {
  'workspace.registered': Omit<WorkspaceView, 'createdAt'>
  'workspace.updated': Partial<WorkspaceView>
  'workspace.deleted': { id?: string }
  'workspace.file.mutated': FileMutation
  'thread.created': ThreadChange
  'thread.forked': ThreadChange & { copiedTurns?: number }
  'thread.updated': ThreadChange
  'thread.deleted': { id?: string }
  'turn.user_message': UserMessage
  'turn.started': Pick<TurnView, 'actorName' | 'model' | 'isolatedUserTurn' | 'triggeredByUserId' | 'triggeredByName'>
  'turn.background': Record<string, unknown>
  'turn.text_delta': TextDelta
  'turn.thought_delta': TextDelta
  'turn.tool': Partial<ToolView> & Pick<ToolView, 'toolCallId'>
  'turn.patch': PatchReview
  'turn.plan': PlanStep[]
  'turn.context': { contextSize: number, contextUsed: number }
  'turn.permission.requested': Omit<PermissionView, 'status' | 'title'> & { title?: string }
  'turn.permission.resolved': Partial<PermissionView> & { auto?: boolean, optionId?: string }
  'turn.completed': TurnEnd
  'turn.interrupted': TurnEnd
  'turn.deleted': { turnIds?: string[] }
  'turn.queued': QueueItem
  'turn.queue_popped': { id?: string }
  'turn.queue_revised': { items: QueueItem[] }
  'turn.queue_prioritized': { id: string }
  'turn.queue_cleared': Record<string, unknown>
  'snapshot.created': Omit<SnapshotView, 'createdAt'> & { createdAt?: string }
  'snapshot.restored': { snapshotId?: string, targetOid: string, workspaceId: string, wholeWorkspace?: boolean }
  'artifact.upserted': Omit<ArtifactView, 'updatedAt'>
  'anchor.created': Omit<AnchorView, 'updatedAt' | 'messages'> & { messages?: SideMessage[] }
  'anchor.updated': Partial<AnchorView>
  'anchor.replied': Omit<SideMessage, 'createdAt'> & { anchorId: string }
  'anchor.deleted': { id: string }
  'scratch.created': Omit<ScratchView, 'createdAt' | 'updatedAt' | 'status'> & Partial<ScratchView>
  'scratch.updated': Partial<ScratchView>
  'scratch.deleted': { id: string }
  'learn.topic.upserted': Omit<LearnTopicView, 'updatedAt'>
  'learn.graph.revised': Record<string, never>
  'learn.practice.changed': Record<string, never>
  'learn.episode.changed': Record<string, never>
  'learn.retell.logged': { topicId: string, attempt: Omit<RetellAttempt, 'createdAt'>, masteryScore: number }
  'usage.recorded': Partial<UsageEntry>
  'agenda.item.saved': AgendaFact
  'agenda.occurrence.changed': AgendaFact
  'agenda.item.deleted': AgendaFact
  'agenda.run.claimed': AgendaFact
  'agenda.run.bound': AgendaFact
  'agenda.run.finished': AgendaFact
  'agenda.item.imported': AgendaFact
  'agenda.item.returned': AgendaFact
  'schedule.updated': { jobId: string, runId: string, status: string }
  '__resync__': Record<string, unknown>
  '__shared_resync__': { ownerUserId?: number }
  'share.granted': ShareControlPayload
  'share.updated': ShareControlPayload
  'share.revoked': ShareControlPayload
  'share.summary.updated': ShareSummaryControlPayload
  'contact.requested': ContactRequestedPayload
  'contact.accepted': ContactAcceptedPayload
  'contact.rejected': ContactRejectedPayload
  'contact.removed': ContactRemovedPayload
}

export interface ShareControlPayload {
  targetType: 'thread' | 'workspace'
  targetId: string
  ownerUserId: number
  ownerUsername?: string
  ownerName?: string
  targetUserId?: number
  title?: string
  permission?: SharePermission
  includeExistingThreads?: boolean
  thread?: SharedThreadView
  workspace?: SharedWorkspaceView
  summary?: ShareSummaryView
  sharedWith?: ShareRecipient[]
}

export interface ShareSummaryControlPayload {
  targetType: 'thread' | 'workspace'
  targetId: string
  ownerUserId: number
  summary: ShareSummaryView
}

export interface SharedArtifactView extends ArtifactView {
  ownerUserId?: number
}

export interface SharedAnchorView extends AnchorView {
  ownerUserId?: number
}

export interface SharedSnapshotView extends SnapshotView {
  ownerUserId?: number
}

export interface SharedBootstrapPayload {
  workspaces?: SharedWorkspaceView[]
  threads?: SharedThreadView[]
  artifacts?: SharedArtifactView[]
  anchors?: SharedAnchorView[]
  snapshots?: SharedSnapshotView[]
}

export type JournalEvent<Kind extends JournalKind = JournalKind> = Omit<Event, 'kind' | 'payload'> & {
  [Name in Kind]: { kind: Name, payload: EventPayload[Name] }
}[Kind]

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
  scheduledThreads?: string[]
  agenda?: AgendaState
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
  familyMembers?: FamilyMember[]
  contactRequests?: ContactRequestView[]
  ownShares?: OwnSharesPayload
  shared?: SharedBootstrapPayload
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
    posture?: string
    nativeBroker?: boolean
    bwrapPath?: string
    bwrapAvailable?: boolean
    allowUnsandboxedNonAdmin?: boolean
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
