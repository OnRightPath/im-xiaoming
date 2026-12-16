import { computed, onScopeDispose, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type {
  AgentTurnPayload,
  CommandPayload,
  ScheduledJob,
  ScheduledRun,
} from '@/kernel/types'
import { useAuthStore } from './auth'
import { useStudioStore } from './studio'

interface SchedulesOverviewResponse {
  jobs?: ScheduledJob[]
  recentRuns?: ScheduledRun[]
  activeJobIds?: string[]
}

export interface JobUpsertPayload {
  id?: string
  name: string
  description?: string
  enabled: boolean
  scheduleKind: 'cron' | 'interval' | 'once' | string
  cronExpr?: string
  intervalSec?: number
  runAt?: string
  timezone: string
  executorKind: 'agent_turn' | 'command' | string
  workspaceId?: string
  payload: AgentTurnPayload | CommandPayload
  misfirePolicy?: string
  concurrencyPolicy?: string
  timeoutSec?: number
}

export const useScheduleStore = defineStore('schedule', () => {
  const auth = useAuthStore()
  const studio = useStudioStore()

  const jobs = ref<ScheduledJob[]>([])
  const recentRuns = ref<ScheduledRun[]>([])
  const runsByJobId = ref<Record<string, ScheduledRun[]>>({})
  const activeJobIds = ref<string[]>([])
  const loading = ref(false)
  const loaded = ref(false)
  const error = ref('')

  let refreshTimer: ReturnType<typeof setTimeout> | null = null
  let loadVersion = 0

  function reset() {
    loadVersion++
    if (refreshTimer) {
      clearTimeout(refreshTimer)
      refreshTimer = null
    }
    jobs.value = []
    recentRuns.value = []
    runsByJobId.value = {}
    activeJobIds.value = []
    loading.value = false
    loaded.value = false
    error.value = ''
  }

  watch([() => studio.sessionEpoch, () => auth.user?.id], reset, { flush: 'sync' })

  watch(() => studio.scheduleRevision, (rev) => {
    if (!rev || (!loaded.value && !loading.value)) return
    if (refreshTimer) clearTimeout(refreshTimer)
    refreshTimer = setTimeout(() => {
      refreshTimer = null
      void load({ silent: true })
    }, 180)
  })

  onScopeDispose(() => {
    if (refreshTimer) {
      clearTimeout(refreshTimer)
      refreshTimer = null
    }
  })

  const activeJobIdSet = computed(() => new Set(activeJobIds.value))
  const enabledJobCount = computed(() => jobs.value.filter((j) => j.enabled).length)
  const runningJobCount = computed(() => activeJobIds.value.length)

  async function load(opts: { silent?: boolean } = {}) {
    const epoch = studio.sessionEpoch
    const ver = ++loadVersion
    if (!opts.silent) loading.value = true
    try {
      const res = await apiGet<SchedulesOverviewResponse>('/api/query/schedules')
      if (epoch !== studio.sessionEpoch || ver !== loadVersion) return
      jobs.value = res.jobs || []
      recentRuns.value = res.recentRuns || []
      activeJobIds.value = res.activeJobIds || []
      error.value = ''
      loaded.value = true

      // Keep the deeper history fetched on expansion and replace updated runs by ID.
      const index: Record<string, ScheduledRun[]> = {}
      const byJob = new Map<string, ScheduledRun[]>()
      for (const run of recentRuns.value) {
        if (!byJob.has(run.jobId)) byJob.set(run.jobId, [])
        byJob.get(run.jobId)!.push(run)
      }
      for (const { id } of jobs.value) {
        const byId = new Map((runsByJobId.value[id] || []).map(run => [run.id, run]))
        for (const run of byJob.get(id) || []) byId.set(run.id, run)
        index[id] = [...byId.values()].sort((a, b) => Date.parse(b.startedAt) - Date.parse(a.startedAt)).slice(0, 50)
      }
      runsByJobId.value = index
    } catch (err: any) {
      if (epoch !== studio.sessionEpoch || ver !== loadVersion) return
      error.value = err?.message || 'Failed to load schedules'
    } finally {
      if (epoch === studio.sessionEpoch && ver === loadVersion) {
        loading.value = false
      }
    }
  }

  async function loadJobRuns(jobId: string, limit = 20) {
    if (!jobId) return []
    const epoch = studio.sessionEpoch
    const userId = auth.user?.id
    const res = await apiGet<{ runs?: ScheduledRun[] }>(
      `/api/query/schedule/runs?jobId=${encodeURIComponent(jobId)}&limit=${limit}`,
    )
    if (epoch !== studio.sessionEpoch || userId !== auth.user?.id) return []
    const runs = res.runs || []
    runsByJobId.value = { ...runsByJobId.value, [jobId]: runs }
    return runs
  }

  async function previewSchedule(params: {
    scheduleKind: string
    cronExpr?: string
    intervalSec?: number
    runAt?: string
    timezone: string
  }): Promise<string[]> {
    const q = new URLSearchParams()
    q.set('scheduleKind', params.scheduleKind)
    if (params.cronExpr) q.set('cronExpr', params.cronExpr)
    if (params.intervalSec) q.set('intervalSec', String(params.intervalSec))
    if (params.runAt) q.set('runAt', params.runAt)
    if (params.timezone) q.set('timezone', params.timezone)
    const res = await apiGet<{ nextRuns?: string[] }>(`/api/query/schedule/preview?${q.toString()}`)
    return res.nextRuns || []
  }

  async function upsertJob(input: JobUpsertPayload) {
    const res = await dispatchCommand<{ ok: boolean; job: ScheduledJob }>('schedule.upsert', { ...input })
    await load({ silent: true })
    return res.job
  }

  async function toggleJob(jobId: string, enabled: boolean) {
    const epoch = studio.sessionEpoch
    const res = await dispatchCommand<{ ok: boolean; job: ScheduledJob }>('schedule.toggle', { jobId, enabled })
    if (epoch !== studio.sessionEpoch) return
    jobs.value = jobs.value.map((j) => (j.id === jobId ? res.job : j))
    return res.job
  }

  async function deleteJob(jobId: string) {
    await dispatchCommand('schedule.delete', { jobId })
    jobs.value = jobs.value.filter((j) => j.id !== jobId)
    const nextMap = { ...runsByJobId.value }
    delete nextMap[jobId]
    runsByJobId.value = nextMap
  }

  async function runNow(jobId: string) {
    const res = await dispatchCommand<{ ok: boolean; run: ScheduledRun }>('schedule.run_now', { jobId })
    await load({ silent: true })
    await loadJobRuns(jobId)
    return res.run
  }

  async function cancelRun(runId: string, jobId?: string) {
    await dispatchCommand('schedule.run.cancel', { runId })
    await load({ silent: true })
    if (jobId) await loadJobRuns(jobId)
  }

  return {
    jobs,
    recentRuns,
    runsByJobId,
    activeJobIds,
    activeJobIdSet,
    loading,
    loaded,
    error,
    enabledJobCount,
    runningJobCount,
    reset,
    load,
    loadJobRuns,
    previewSchedule,
    upsertJob,
    toggleJob,
    deleteJob,
    runNow,
    cancelRun,
  }
})
