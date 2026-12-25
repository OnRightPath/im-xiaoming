export type JournalKind =
  | "workspace.registered"
  | "workspace.updated"
  | "workspace.deleted"
  | "workspace.file.mutated"
  | "thread.created"
  | "thread.forked"
  | "thread.updated"
  | "thread.deleted"
  | "turn.user_message"
  | "turn.started"
  | "turn.background"
  | "turn.text_delta"
  | "turn.thought_delta"
  | "turn.tool"
  | "turn.patch"
  | "turn.plan"
  | "turn.context"
  | "turn.permission.requested"
  | "turn.permission.resolved"
  | "turn.completed"
  | "turn.interrupted"
  | "turn.deleted"
  | "turn.queued"
  | "turn.queue_popped"
  | "turn.queue_revised"
  | "turn.queue_prioritized"
  | "turn.queue_cleared"
  | "snapshot.created"
  | "snapshot.restored"
  | "artifact.upserted"
  | "anchor.created"
  | "anchor.updated"
  | "anchor.replied"
  | "anchor.deleted"
  | "scratch.created"
  | "scratch.updated"
  | "scratch.deleted"
  | "learn.topic.upserted"
  | "learn.retell.logged"
  | "learn.graph.revised"
  | "learn.practice.changed"
  | "learn.episode.changed"
  | "usage.recorded"
  | "agenda.item.saved"
  | "agenda.occurrence.changed"
  | "agenda.item.deleted"
  | "agenda.run.claimed"
  | "agenda.run.bound"
  | "agenda.run.finished"
  | "agenda.item.imported"
  | "agenda.item.returned"
  | "schedule.updated"
  | "__resync__"
  | "share.granted"
  | "share.updated"
  | "share.revoked"
  | "share.summary.updated"
  | "__shared_resync__"
  | "contact.requested"
  | "contact.accepted"
  | "contact.rejected"
  | "contact.removed"

export interface Event {
  seq: number
  id: string
  kind: JournalKind
  ownerUserId?: number
  workspaceId?: string
  threadId?: string
  turnId?: string
  actorId?: string
  payload: unknown
  ts: string
}

export interface FileMutation {
  op: string
  path: string
  size?: number
  redline?: boolean
  edits?: number
  action?: string
}

export interface TextDelta {
  text: string
}

export interface QueueItem {
  practiceAgent?: string
  practiceWorkspace?: string
  accessId?: string
  id: string
  content: string
  isolatedTargets?: string[]
  senderUserId?: number
  senderUsername?: string
  senderName?: string
}

export interface UserMessage {
  practiceAgent?: string
  practiceWorkspace?: string
  accessId?: string
  unresolved?: boolean
  content: string
  awaitingStart?: boolean
  isolatedTargets?: string[]
  senderUserId?: number
  senderUsername?: string
  senderName?: string
  humanOnly?: boolean
}

export interface SnapshotView {
  directoryKey?: string
  treeId?: string
  share?: string
  agent?: string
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

export interface AgendaSlot {
  start?: string
  end?: string
  due?: string
}

export interface AgendaSchedule {
  slot: AgendaSlot
  timezone: string
  repeat?: string
  every?: number
}

export interface AgendaException {
  slot: AgendaSlot
  status?: string
  at: string
}

export interface AgendaSource {
  kind: string
  ref: string
  workspaceId?: string
}

export interface AgendaItem {
  id: string
  version: number
  title: string
  description?: string
  priority?: number
  tags?: string[]
  owner: string
  parentId?: string
  source?: AgendaSource
  schedule: AgendaSchedule
  series?: number
  position: number
  exceptions?: Record<string, AgendaException>
  changes?: Record<string, AgendaSlot>
  actions: AgendaAction[]
  legacyId?: string
  done: boolean
  completedAt?: string
  deleted?: boolean
  updatedAt: string
}

export interface AgendaAction {
  id: string
  name: string
  enabled: boolean
  executorKind: string
  workspaceId?: string
  payload?: unknown
  scheduleKind: string
  timezone?: string
  cronExpr?: string
  intervalSec?: number
  runAt?: string
  anchor?: string
  offsetMinutes?: number
  misfirePolicy: string
  graceMinutes?: number
  concurrencyPolicy: string
  timeoutSec: number
  watch?: boolean
  revision: number
  nextAt?: string
  nextPosition: number
  lastSuccess?: string
  baseline?: string
  contextId?: string
}

export interface AgendaApproval {
  turnId: string
  permission: unknown
}

export interface AgendaRun {
  id: string
  itemId: string
  actionId: string
  name: string
  version: number
  revision: number
  trigger: string
  key: string
  attempt: number
  position: number
  scheduledAt?: string
  startedAt: string
  expiresAt: string
  finishedAt?: string
  status: string
  summary?: string
  error?: string
  result?: boolean
  changed?: boolean
  link?: string
  deadline?: string
  threadId?: string
  approvals?: Record<string, AgendaApproval>
}

export interface AgendaReceipt {
  requestHash?: string
  itemId: string
  version: number
  runId?: string
}

export interface AgendaFact {
  requestHash?: string
  requestId?: string
  item?: AgendaItem
  run?: AgendaRun
}

export interface AgendaState {
  seq: number
  items: Record<string, AgendaItem>
  runs: Record<string, AgendaRun[]>
  requests?: Record<string, AgendaReceipt>
  consumed?: Record<string, boolean>
}

export interface AgendaEntry {
  itemId: string
  position: number
  slot: AgendaSlot
  at: string
  end?: string
  due?: string
  status?: string
}
