<script setup lang="ts">
import { ref, watch } from 'vue'
import { dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { t } from '@/i18n'
import { extractErrorMessage } from '@/utils/errorMessage'

interface Edits { total: number; unaided: number; conflict: number; assisted: number; unknown: number }
interface Metrics {
  saved: number
  first: Edits
  delayed: Edits
  otherThread: number
  pending: number
  missing: number
  excluded: number
}
const props = defineProps<{ workspaceId: string; since: number }>()
const studio = useStudioStore()
const metrics = ref<Metrics>()
const busy = ref(false)
const error = ref('')
watch([() => studio.sessionEpoch, () => studio.activeWorkspaceId], () => {
  metrics.value = undefined
  error.value = ''
})

async function toggle() {
  if (metrics.value) { metrics.value = undefined; return }
  const workspaceId = props.workspaceId
  const epoch = studio.sessionEpoch
  const active = () => workspaceId === studio.activeWorkspaceId && epoch === studio.sessionEpoch
  if (!active() || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const res = await dispatchCommand<{ seq: number; metrics: Metrics }>('learn.episode', { action: 'metrics', workspaceId })
    if (!active()) return
    if (res.seq < props.since) throw new Error(t('学习资料已变化，请重新核对。'))
    metrics.value = res.metrics
  } catch (cause) {
    if (active()) error.value = extractErrorMessage(cause, t('操作失败'))
  } finally { busy.value = false }
}
</script>

<template>
  <button type="button" :aria-expanded="!!metrics" :disabled="busy" @click="toggle">
    {{ busy ? t('正在处理…') : metrics ? t('收起任务统计') : t('查看任务统计') }}
  </button>
  <p v-if="error" role="alert">{{ error }}</p>
  <section v-if="metrics" aria-live="polite">
    <small>{{ t('本工作区最近保存的 {0} 条有效记录（最多 256 条）', [metrics.saved]) }}</small>
    <div v-for="key in (['first', 'delayed'] as const)" :key="key">
      <strong>{{ key === 'first' ? t('按轴序核对') : t('隔日换轴或换序') }}</strong>
      <template v-if="metrics[key].total">
        <span>{{ t('首次独立改对 {0}/{1} 次（{2}%）', [metrics[key].unaided, metrics[key].total,
          +(100 * metrics[key].unaided / metrics[key].total).toFixed(1)]) }}</span>
        <small>{{ t('不符 {0} · 有帮助 {1} · 未知 {2}', [metrics[key].conflict, metrics[key].assisted, metrics[key].unknown]) }}</small>
      </template>
      <span v-else>{{ t('暂无可比较的记录') }}</span>
    </div>
    <small v-if="metrics.delayed.total">{{ t('其中 {0} 次在另一段对话中接续', [metrics.otherThread]) }}</small>
    <template v-if="metrics.first.total">
      <small>{{ t('首次接续修改需在 1 至 30 天内，使用同一组轴名并换轴或换序。') }}</small>
      <small>{{ t('尚在等待 {0} · 到期无记录 {1} · 不满足条件 {2}', [metrics.pending, metrics.missing, metrics.excluded]) }}</small>
    </template>
    <small>{{ t('只统计本人保存的修改，不能据此确定教法效果。') }}</small>
  </section>
</template>

<style scoped>
button { color: var(--ink-primary); background: var(--bg-subtle); border-radius: 10px; padding: 6px 10px; min-height: 44px; font-size: 13px; }
section, div { display: grid; gap: 5px; overflow-wrap: anywhere; }
section { padding: 8px 0 12px; color: var(--ink-secondary); font-variant-numeric: tabular-nums; }
div { margin: 4px 0; color: var(--ink-primary); }
small { color: var(--ink-secondary); line-height: 1.5; }
</style>
