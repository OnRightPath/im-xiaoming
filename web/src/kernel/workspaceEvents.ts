import type { JournalEvent, JournalKind } from './types'

const fileEvents = new Set<JournalKind>(['workspace.file.mutated', 'snapshot.created', 'snapshot.restored', 'turn.patch'])

export function lastFileChange(events: JournalEvent[], workspaceId?: string) {
  return events.find(event => fileEvents.has(event.kind) && (!event.workspaceId || event.workspaceId === workspaceId))
}
