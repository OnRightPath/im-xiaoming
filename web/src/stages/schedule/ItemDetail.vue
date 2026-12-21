<script setup lang="ts">
import { computed, ref } from 'vue'
import { t as tr } from '@/i18n'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type { AgendaEntry, AgendaItem, AgendaRun } from '@/kernel/journal.generated'
import type { PermissionView, ScheduledRun } from '@/kernel/types'
import { useStudioStore } from '@/stores/studio'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStageStore } from '@/stores/stageStore'
import { extractErrorMessage } from '@/utils/errorMessage'
import PermissionCard from '@/thread/PermissionCard.vue'
import TaskHistory from '@/learning/TaskHistory.vue'

const props = defineProps<{ item: AgendaItem, entry?: AgendaEntry }>()
const emit = defineEmits<{ select: [id: string] }>()
const schedule = useScheduleStore()
const studio = useStudioStore()
const stage = useStageStore()
const error = ref('')
const earlier = ref<AgendaRun[]>([])
const legacy = ref<ScheduledRun[]>([])
const before = ref<number>()
const loading = ref(false)
const result = ref<{ id: string, body: string }>()
const labels: Record<string, string> = {
  running: '运行中', succeeded: '执行成功', failed: '失败', cancelled: '已中止', skipped: '已跳过', uncertain: '待核实', verified: '已核实',
}
const sources: Record<string, string> = { scratch: '随记', learn: '白板', thread: '对话', canvas: '画布', agenda: '日程' }
const repeats: Record<string, string> = { daily: '天', weekly: '周', monthly: '月', after: '完成后按天' }
const slot = computed(() => props.entry?.slot || props.item.schedule.slot)
const children = computed(() => schedule.items.filter(child => child.parentId === props.item.id))
const recent = computed(() => new Map((schedule.agenda.runs[props.item.id] || []).map(run => [run.id, run])))
const runs = computed(() => {
  const history = new Map(recent.value)
  for (const run of earlier.value) {
    if (!history.has(run.id)) history.set(run.id, run)
  }
  const retried = new Set(Array.from(history.values()).filter(run => run.trigger === 'retry').map(run => run.key))
  return Array.from(history.values(), run => {
    if (run.status !== 'uncertain' || recent.value.has(run.id) || !retried.has(run.key)) return run
    return { ...run, status: 'verified', summary: tr('已确认未执行并重试') }
  })
})
function permission(value: unknown) {
  return { ...value as PermissionView, status: 'pending' } as PermissionView
}
function when(value?: string) { return value && new Date(value).toLocaleString() }

async function perform(task: () => Promise<unknown>) {
  if (loading.value) return
  error.value = ''
  loading.value = true
  try { await task() } catch (cause: unknown) { error.value = extractErrorMessage(cause, String(cause)) }
  finally { loading.value = false }
}
function loadMore() {
  void perform(async () => {
    const count = runs.value.length
    do {
      const data = await apiGet<{ runs: AgendaRun[], before: number }>(
        '/api/query/agenda/history?id=' + encodeURIComponent(props.item.id) + '&before=' + (before.value || 0),
      )
      earlier.value.push(...data.runs)
      before.value = data.before
    } while (before.value && runs.value.length === count)
  })
}
function loadLegacy() {
  void perform(async () => {
    const data = await apiGet<{ runs: ScheduledRun[] }>('/api/query/schedule/runs?limit=50&jobId=' + encodeURIComponent(props.item.legacyId!))
    legacy.value = data.runs
  })
}
function openResult(run: AgendaRun) {
  if (result.value?.id === run.id) { result.value = undefined; return }
  void perform(async () => {
    const data = await apiGet<{ body: string }>('/api/query/agenda/result?id=' + encodeURIComponent(run.id))
    result.value = { id: run.id, body: data.body }
  })
}
function saveToCanvas() {
  const workspaceId = studio.activeWorkspace?.id
  if (!workspaceId || !result.value) return
  const path = 'agenda-' + result.value.id + '.md'
  const epoch = studio.sessionEpoch
  const content = result.value.body
  void perform(async () => {
    await dispatchCommand('workspace.file.write', { workspaceId, path, content, version: '' })
    if (epoch === studio.sessionEpoch && studio.activeWorkspace?.id === workspaceId) studio.openFile(path)
  })
}
function discuss(run: AgendaRun) {
  studio.insertQuote([props.item.title, run.summary, run.link].filter(Boolean).join('\n'))
  stage.closeSchedule()
}
const reviewId = ref('')
function followSource() {
  const source = props.item.source
  if (!source) return
  if (source.kind === 'learn' && source.ref.startsWith('episode/v1/')) {
    if (!source.workspaceId || source.workspaceId !== studio.activeWorkspaceId) error.value = tr('请先切回原工作区')
    else reviewId.value = reviewId.value === props.item.id ? '' : props.item.id
    return
  }
  if (source.kind === 'learn' && source.ref.startsWith('goal/v1/')) {
    if (!source.workspaceId) error.value = tr('来源已不可用')
    else stage.practiceSeed = { workspaceId: source.workspaceId, recordId: source.ref.slice(8), agendaId: props.item.id }
    return
  }
  if (source.kind === 'thread' || source.kind === 'learn') {
    if (!studio.projected.threads.some(thread => thread.id === source.ref)) error.value = tr('来源已不可用')
    else if (source.kind === 'learn') stage.openWhiteboard({ threadId: source.ref, quote: props.item.title })
    else {
      stage.closeSchedule()
      void studio.selectThread(source.ref)
    }
  } else if (source.kind === 'canvas') {
    const workspace = studio.projected.workspaces.find(candidate => candidate.id === source.workspaceId)
    if (workspace) studio.openFile(workspace.path + '/' + source.ref)
    else error.value = tr('来源已不可用')
  } else if (source.kind === 'scratch') {
    if (studio.projected.scratches.some(note => note.id === source.ref)) stage.openScratch(studio.isMobile, source.ref)
    else error.value = tr('来源已不可用')
  }
}
</script>

<template>
  <div class="content detail">
    <TaskHistory v-if="reviewId === item.id && item.source?.workspaceId && item.source.workspaceId === studio.activeWorkspaceId && item.source.ref.startsWith('episode/v1/')"
      :key="item.id + item.source.ref" :workspace-id="item.source.workspaceId" :agenda-id="item.id"
      :source-id="item.source.ref.slice(11)" @close="reviewId = ''" />
    <p v-if="item.description" class="description">{{ item.description }}</p>
    <div class="row">
      <small v-if="slot.start">{{ tr('开始') }} {{ slot.start.replace('T', ' ') }}</small>
      <small v-if="slot.end">{{ tr('结束') }} {{ slot.end.replace('T', ' ') }}</small>
      <small v-if="slot.due">{{ tr('截止') }} {{ slot.due.replace('T', ' ') }}</small>
      <small v-if="slot.start || slot.due">{{ item.schedule.timezone }}</small>
      <small v-if="item.schedule.repeat">{{ tr('重复') }} · {{ item.schedule.every }} {{ tr(repeats[item.schedule.repeat]) }}</small>
    </div>
    <div class="row">
      <button v-if="item.source?.ref && item.source.kind !== 'agenda'" @click="followSource">{{ tr('来源') }} · {{ tr(sources[item.source.kind]) }}</button>
    </div>
    <div v-if="children.length" class="row">
      <button v-for="child in children" :key="child.id" :disabled="child.done" @click="emit('select', child.id)">
        {{ child.done ? '✓' : '○' }} {{ child.title }}
      </button>
    </div>
    <template v-if="!item.done">
      <section v-for="action in item.actions" :key="action.id" class="action">
        <div class="row">
          <strong>{{ action.name }}</strong>
        </div>
        <small>{{ !action.enabled ? tr('已停用') : action.nextAt ? tr('下次执行时间（本地）{0}', [when(action.nextAt)]) : tr('没有未来触发时间，请检查事项时间') }}</small>
        <p v-if="action.watch">{{ tr('最近成功检查') }} · {{ when(action.lastSuccess) || tr('尚未成功') }}</p>
      </section>
    </template>
    <p v-if="error" class="danger" role="alert">{{ error }}</p>
    <h3 v-if="runs.length">{{ tr('运行记录') }}</h3>
    <section v-for="run in runs" :key="run.id" class="run">
      <div class="row">
        <strong>{{ run.name }}</strong>
        <span :class="run.status">{{ tr(labels[run.status] || run.status) }}</span>
        <small>{{ when(run.startedAt) }} · {{ run.trigger === 'scheduled' ? tr('定时') : run.trigger === 'retry' ? tr('重试') : tr('手动') }}</small>
        <small v-if="run.version !== item.version">{{ tr('对应旧安排') }}</small>
      </div>
      <PermissionCard v-for="(request, id) in run.status === 'running' ? run.approvals : undefined" :key="id" :thread-id="run.threadId || ''" :turn-id="request.turnId" :permission="permission(request.permission)" />
      <pre v-if="run.summary">{{ run.summary }}</pre>
      <p v-if="run.error && run.error !== run.summary" class="danger">{{ run.error }}</p>
      <div class="row">
        <a v-if="run.link && /^https?:\/\//.test(run.link)" :href="run.link" target="_blank" rel="noopener noreferrer">{{ tr('查看原文') }}</a>
        <button v-if="run.result" @click="openResult(run)">{{ result?.id === run.id ? tr('收起成果') : tr('查看成果') }}</button>
        <button v-if="run.summary" @click="discuss(run)">{{ tr('带回对话') }}</button>
      </div>
      <template v-if="result?.id === run.id">
        <pre>{{ result.body }}</pre>
        <button v-if="studio.activeWorkspace" @click="saveToCanvas">{{ tr('保存到 {0} 并在画布打开', [studio.activeWorkspace.name]) }}</button>
      </template>
    </section>
    <button v-if="runs.length >= 20 && before !== 0" :disabled="loading" @click="loadMore">{{ tr('更早记录') }}</button>
    <details v-if="item.legacyId" @toggle="!legacy.length && loadLegacy()">
      <summary>{{ tr('迁移前的运行记录') }}</summary>
      <div v-for="record in legacy" :key="record.id" class="run">
        <small>{{ when(record.startedAt) }} · {{ tr(labels[record.status] || record.status) }}</small>
        <pre>{{ record.outputSummary || record.errorText }}</pre>
        <p v-if="record.outputSummary && record.errorText !== record.outputSummary" class="danger">{{ record.errorText }}</p>
      </div>
      <p v-if="!loading && !legacy.length">{{ tr('暂无运行记录') }}</p>
    </details>
  </div>
</template>

<style scoped>
.detail { padding: 4px 7px 10px; }
.run, .action { border-top: 1px solid var(--glass-border); padding-top: 12px; }
.run { display: grid; grid-template-columns: minmax(0,1fr); gap: 8px; }
pre, .description { white-space: pre-wrap; margin: 0; max-height: 300px; overflow: auto; font: inherit; line-height: 1.6; }
a { color: var(--accent-color); }
</style>
