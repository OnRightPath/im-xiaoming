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
  let windowQuery = ''
  let serial = 0
  let retry: { key: string, id: string } | undefined

  watch(() => studio.sessionEpoch, () => {
    serial++
    entries.value = []
    transfers.value = []
    windowQuery = error.value = ''
    retry = undefined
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

  async function command(kind: string, item: AgendaItem, extra: Record<string, unknown> = {}) {
    if (busy.value) return
    const epoch = studio.sessionEpoch
    const input = { itemId: item.id, version: item.version, ...(kind === 'save' ? { item: editableFields(item) } : {}), ...extra }
    const key = JSON.stringify([kind, input])
    if (retry?.key !== key) retry = { key, id: makeClientId() }
    busy.value = true
    try {
      const response = await dispatchCommand<{ receipt: AgendaReceipt }>('agenda.' + kind, { ...input, requestId: retry.id })
      if (epoch !== studio.sessionEpoch) return
      retry = undefined
      if (!studio.wsConnected) await refresh(true)
      return response.receipt
    } finally {
      if (epoch === studio.sessionEpoch) busy.value = false
    }
  }

  return { agenda, items, entries, transfers, busy, error, command, loadWindow, refresh }
})
