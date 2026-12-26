import { onBeforeUnmount, onMounted, ref, shallowRef, type Ref } from 'vue'
import { t as tr } from '@/i18n'
import { apiGet } from '@/kernel/protocol'
import type { HostMetrics } from '@/kernel/types'
import { extractErrorMessage } from './errorMessage'
import {
  MONITOR_POLL_MS,
  hostMetricsCache,
  isHostMetricsCacheFresh,
  recordHostMetricsSampleImmutable,
} from './hostMetrics'

interface MetricsSubscriber {
  paused: Ref<boolean>
}

// Module-level ref-counted singleton poller so MonitorSurface and MonitorPopover
// share a single 2s /api/query/host-metrics stream when mounted simultaneously.
const sharedMetrics = shallowRef<HostMetrics | null>(null)
const sharedCpuHistory = shallowRef<number[]>([])
const sharedMemHistory = shallowRef<number[]>([])
const sharedNetRxHistory = shallowRef<number[]>([])
const sharedNetTxHistory = shallowRef<number[]>([])
const sharedTempHistory = shallowRef<number[]>([])
const sharedErrorMsg = ref('')

const subscribers = new Set<MetricsSubscriber>()
let pollTimer: ReturnType<typeof setInterval> | null = null
let activeAbort: AbortController | null = null
let inFlight = false
let visibilityBound = false
let lastPollFinishedAt = 0

function hydrateFromCacheIfNeeded() {
  if (sharedMetrics.value) return
  if (isHostMetricsCacheFresh()) {
    sharedMetrics.value = hostMetricsCache.metrics
    sharedCpuHistory.value = hostMetricsCache.cpu
    sharedMemHistory.value = hostMetricsCache.mem
    sharedNetRxHistory.value = hostMetricsCache.netRx
    sharedNetTxHistory.value = hostMetricsCache.netTx
    sharedTempHistory.value = hostMetricsCache.temp
  }
}

function hasActiveUnpausedSubscriber(): boolean {
  for (const sub of subscribers) {
    if (!sub.paused.value) return true
  }
  return false
}

async function pollOnce(): Promise<void> {
  if (inFlight || subscribers.size === 0) return
  inFlight = true
  const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
  activeAbort = ctrl
  try {
    const data = await apiGet<HostMetrics>(
      '/api/query/host-metrics',
      ctrl ? { signal: ctrl.signal } : undefined,
    )
    if (subscribers.size === 0) return
    sharedMetrics.value = data
    sharedErrorMsg.value = ''
    lastPollFinishedAt = Date.now()
    const next = recordHostMetricsSampleImmutable(
      data,
      sharedCpuHistory.value,
      sharedMemHistory.value,
      sharedNetRxHistory.value,
      sharedNetTxHistory.value,
      sharedTempHistory.value,
    )
    sharedCpuHistory.value = next.cpu
    sharedMemHistory.value = next.mem
    sharedNetRxHistory.value = next.netRx
    sharedNetTxHistory.value = next.netTx
    sharedTempHistory.value = next.temp
  } catch (err: unknown) {
    if (err && typeof err === 'object' && (err as { name?: string }).name === 'AbortError') return
    if (subscribers.size > 0) {
      sharedErrorMsg.value = extractErrorMessage(err, tr('获取服务器指标失败'))
    }
  } finally {
    if (activeAbort === ctrl) activeAbort = null
    inFlight = false
  }
}

function onVisibilityChange() {
  if (typeof document !== 'undefined' && !document.hidden && hasActiveUnpausedSubscriber()) {
    void pollOnce()
  }
}

function ensurePollerRunning() {
  if (!visibilityBound && typeof document !== 'undefined') {
    visibilityBound = true
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
  if (pollTimer === null) {
    pollTimer = setInterval(() => {
      if (typeof document !== 'undefined' && document.hidden) return
      if (!hasActiveUnpausedSubscriber()) return
      void pollOnce()
    }, MONITOR_POLL_MS)
  }
}

function stopPollerIfIdle() {
  if (subscribers.size > 0) return
  if (activeAbort) {
    activeAbort.abort()
    activeAbort = null
  }
  if (pollTimer !== null) {
    clearInterval(pollTimer)
    pollTimer = null
  }
  if (visibilityBound && typeof document !== 'undefined') {
    visibilityBound = false
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
}

export function useHostMetrics() {
  hydrateFromCacheIfNeeded()
  const loading = ref(!sharedMetrics.value)
  const refreshing = ref(false)
  const paused = ref(false)
  const subscriber: MetricsSubscriber = { paused }
  let refreshTimer: ReturnType<typeof setTimeout> | null = null

  async function fetchMetrics(manual = false) {
    if (manual) refreshing.value = true
    try {
      await pollOnce()
    } finally {
      loading.value = false
      if (manual) {
        if (refreshTimer) clearTimeout(refreshTimer)
        refreshTimer = setTimeout(() => {
          refreshing.value = false
          refreshTimer = null
        }, 260)
      }
    }
  }

  function togglePause() {
    paused.value = !paused.value
    if (!paused.value) {
      void fetchMetrics(false)
    }
  }

  onMounted(() => {
    subscribers.add(subscriber)
    ensurePollerRunning()
    const withinPollWindow =
      sharedMetrics.value !== null && Date.now() - lastPollFinishedAt < MONITOR_POLL_MS
    if (!withinPollWindow) {
      void fetchMetrics(false)
    } else {
      loading.value = false
    }
  })

  onBeforeUnmount(() => {
    subscribers.delete(subscriber)
    if (refreshTimer) {
      clearTimeout(refreshTimer)
      refreshTimer = null
    }
    stopPollerIfIdle()
  })

  return {
    metrics: sharedMetrics,
    cpuHistory: sharedCpuHistory,
    memHistory: sharedMemHistory,
    netRxHistory: sharedNetRxHistory,
    netTxHistory: sharedNetTxHistory,
    tempHistory: sharedTempHistory,
    errorMsg: sharedErrorMsg,
    loading,
    refreshing,
    paused,
    fetchMetrics,
    togglePause,
  }
}
