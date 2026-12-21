import { computed, markRaw, reactive, shallowReactive } from 'vue'
import { apiGet } from '@/kernel/protocol'
import type { AgentMeta } from '@/kernel/types'

interface Selection {
  agentId: string
  workspaceId: string
  model: string
  threadId: string
}

const softTTL = 10 * 60_000
const hardTTL = 60 * 60_000
const maxEntries = 128

export function createAgentMetadata(selection: (id: string) => Selection, active: () => string) {
  const agentMetaById = reactive<Record<string, AgentMeta>>({})
  const agentAuthNeeded = reactive<Record<string, boolean>>({})
  const source = reactive<Record<string, string>>({})
  const cache = shallowReactive(new Map<string, { selection: Selection, meta: AgentMeta, at: number }>())
  const pending = shallowReactive(new Map<string, { id: string, visible: boolean, request: Promise<void> }>())
  const probingAgent = computed(() => {
    const id = active()
    if (id) return !!pending.get(JSON.stringify(selection(id)))?.visible
    return Array.from(pending.values()).some(p => p.visible)
  })

  function invalidateAgentMeta(id?: string) {
    for (const [key, item] of cache) if (!id || item.selection.agentId === id) cache.delete(key)
    for (const [key, item] of pending) if (!id || item.id === id) pending.delete(key)
    for (const record of [source, agentMetaById, agentAuthNeeded]) {
      if (id) delete record[id]
      else for (const key of Object.keys(record)) delete record[key]
    }
  }

  function agentMetaFor(id: string): AgentMeta | null {
    if (!id) return null
    if (source[id] === undefined && agentMetaById[id]) return agentMetaById[id]
    const current = selection(id)
    const exact = cache.get(JSON.stringify(current))
    if (exact && Date.now() - exact.at < hardTTL) return exact.meta
    // Only the model list is shared. Modes, effort, speed and slash commands
    // belong to the specific session that reported them.
    let latest: { meta: AgentMeta, at: number } | undefined
    for (const entry of cache.values()) {
      if (entry.selection.agentId !== id || entry.selection.workspaceId !== current.workspaceId ||
          Date.now() - entry.at >= hardTTL || (latest && latest.at >= entry.at)) continue
      latest = entry
    }
    const models = latest?.meta.configOptions?.find(option => option.id === 'model' || option.category === 'model')
    if (!models?.options?.length) return null
    return { agentId: id, configOptions: [{ ...models, currentValue: current.model }] }
  }

  async function loadAgentMeta(id: string, force = false, commands = false): Promise<void> {
    if (!id) return
    const selected = selection(id)
    const key = JSON.stringify(selected)
    const previous = cache.get(key)
    if (previous && Date.now() - previous.at >= hardTTL) cache.delete(key)
    if (!force) {
      const existing = pending.get(key)
      if (existing) return existing.request
      if (!commands && previous && Date.now() - previous.at < softTTL && !previous.meta.refreshing) {
        agentMetaById[id] = previous.meta
        source[id] = key
        return
      }
    }
    const visible = force || !agentMetaFor(id)
    const params = new URLSearchParams({ ...selected })
    if (force) params.set('force', '1')
    else if (previous) params.set('wait', '1')
    let request!: Promise<void>
    request = (async () => {
      try {
        // A newly opened tab can receive a soft-expired result from the server.
        // Show it now, then join its single background refresh.
        for (let attempt = 0; attempt < 2; attempt++) {
          const res = await apiGet<{ meta?: AgentMeta, authRequired?: boolean }>(
            '/api/query/agent/meta?' + params.toString(),
          )
          if (pending.get(key)?.request !== request) return
          if (JSON.stringify(selection(id)) !== key) {
            // A forced refresh replaces the agent's catalogue even when the
            // user has switched threads since clicking refresh.
            if (force && res.meta) {
              invalidateAgentMeta(id)
              if (active() === id) void loadAgentMeta(id)
            }
            return
          }
          if (res.authRequired) {
            invalidateAgentMeta(id)
            agentAuthNeeded[id] = true
            return
          }
          if (!res.meta) return
          if (force || attempt > 0 || (previous && !commands)) {
            for (const [k, entry] of cache) {
              if (entry.selection.agentId === id) cache.delete(k)
            }
          }
          const meta = markRaw(res.meta)
          cache.delete(key)
          if (cache.size >= maxEntries) cache.delete(cache.keys().next().value!)
          cache.set(key, { selection: selected, meta, at: Date.now() })
          agentAuthNeeded[id] = false
          agentMetaById[id] = meta
          source[id] = key
          if (!meta.refreshing) return
          pending.set(key, { id, visible: false, request })
          params.set('wait', '1')
        }
      } catch {
        // A failed refresh leaves a still-usable catalogue in place.
      } finally {
        if (pending.get(key)?.request === request) pending.delete(key)
      }
    })()
    pending.set(key, { id, visible, request })
    return request
  }

  return { agentMetaById, agentAuthNeeded, agentMetaFor, loadAgentMeta, invalidateAgentMeta, probingAgent }
}
