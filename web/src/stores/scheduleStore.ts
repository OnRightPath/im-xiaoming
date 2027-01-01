import { computed, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { t as tr } from '@/i18n'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type { AgendaEntry, AgendaItem, AgendaReceipt, AgendaState } from '@/kernel/journal.generated'
import { extractErrorMessage } from '@/utils/errorMessage'
import { useStudioStore } from './studio'
import { makeClientId } from './threadModule'

function editableFields(item: AgendaItem) {
  const { title, description, priority, tags, owner, parentId, source, schedule, actions } = item
  return {
    title,
    description,
    priority: priority || 0,
    tags: tags || [],
    owner,
    parentId,
    source,
    schedule,
    actions: (actions || []).map(action => {
      const { nextAt, nextPosition, lastSuccess, baseline, contextId, revision, ...config } = action
      if (config.executorKind === 'reminder') delete config.payload
      return config
    }),
  }
}

export const useScheduleStore = defineStore('schedule', () => {
  const studio = useStudioStore()
  const agenda = computed(() => studio.projected.agenda)
  const items = computed(() => Object.values(agenda.value?.items || {}).filter(item => !item.deleted))
  const entries = ref<AgendaEntry[]>([])
  type Transfer = { id: string, name: string, phase: string, enabled: boolean }
  const transfers = ref<Transfer[]>([])
  const error = ref('')
  const busy = ref(false)
  let tail: Promise<void> | undefined
  let acknowledged: AgendaItem | undefined
  let windowQuery = ''
  let serial = 0
  let retry: { key: string, id: string } | undefined

  watch(() => studio.sessionEpoch, () => {
    serial++
    entries.value = []
    transfers.value = []
    windowQuery = error.value = ''
    retry = undefined
    tail = acknowledged = undefined
    busy.value = false
  }, { flush: 'sync' })

  async function loadWindow(from: Date, until: Date, snapshot = false) {
    windowQuery = new URLSearchParams({ from: from.toISOString(), until: until.toISOString() }).toString()
    await refresh(snapshot)
  }

  async function refresh(snapshot = false) {
    if (!windowQuery) return
    const request = ++serial
    try {
      const data = await apiGet<{ seq: number, entries: AgendaEntry[], transfers?: Transfer[], agenda?: AgendaState }>(
        '/api/query/agenda?' + windowQuery + (snapshot ? '&snapshot=1' : ''),
      )
      if (request !== serial || data.seq < agenda.value.seq) return
      if (data.agenda && data.agenda.seq > agenda.value.seq) {
        studio.projected.agenda = {
          seq: data.agenda.seq,
          items: data.agenda.items || {},
          runs: data.agenda.runs || {},
        }
      }
      entries.value = data.entries || []
      transfers.value = data.transfers || []
      error.value = ''
    } catch (cause) {
      if (request === serial) error.value = extractErrorMessage(cause, tr('操作失败'))
    }
  }

  async function command(kind: string, item: AgendaItem, extra: Record<string, unknown> = {},
    mutate?: (base: AgendaItem) => AgendaItem) {
    const epoch = studio.sessionEpoch
    const previous = tail
    let release!: () => void
    const pending = new Promise<void>(resolve => { release = resolve })
    tail = pending
    busy.value = true
    try {
      if (previous) await previous
      if (epoch !== studio.sessionEpoch) return
      // Only replay a field mutation on our own acknowledged save. A newer
      // remote version must still fail the server's compare-and-swap.
      let fields: string[] | undefined
      let changes: Record<string, unknown> | undefined
      if (mutate) {
        const base = acknowledged?.id === item.id && acknowledged.version > item.version ? acknowledged : item
        item = mutate(base)
        const before: Record<string, unknown> = editableFields(base)
        changes = Object.fromEntries(Object.entries(editableFields(item)).filter(
          ([field, value]) => JSON.stringify(value) !== JSON.stringify(before[field]),
        ))
        fields = Object.keys(changes)
        if (!fields.length) return { itemId: base.id, version: base.version }
      }
      const input = {
        itemId: item.id, version: item.version,
        ...(kind === 'save' ? { item: changes ?? editableFields(item), fields } : {}),
        ...extra,
      }
      const key = JSON.stringify([kind, input])
      if (retry?.key !== key) retry = { key, id: makeClientId() }
      const response = await dispatchCommand<{ receipt: AgendaReceipt, item?: AgendaItem }>('agenda.' + kind, { ...input, requestId: retry.id })
      if (epoch !== studio.sessionEpoch) return
      retry = undefined
      if (kind === 'save' && item.id && response.receipt) {
        acknowledged = response.item || { ...item, version: response.receipt.version }
      }
      if (!studio.wsConnected) await refresh(true)
      return response.receipt
    } finally {
      release()
      if (tail === pending) {
        tail = undefined
        busy.value = false
      }
    }
  }

  return { agenda, items, entries, transfers, busy, error, command, loadWindow, refresh }
})
