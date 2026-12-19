<script setup lang="ts">
import { computed, ref } from 'vue'
import { t as tr } from '@/i18n'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type { AgendaAction, AgendaEntry, AgendaItem, AgendaRun, AgendaSlot } from '@/kernel/journal.generated'
import type { PermissionView, ScheduledRun } from '@/kernel/types'
import { useStudioStore } from '@/stores/studio'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStageStore } from '@/stores/stageStore'
import PermissionCard from '@/thread/PermissionCard.vue'
import TaskHistory from '@/learning/TaskHistory.vue'
import SlotFields from './SlotFields.vue'
import { newItem } from './planning'

const props = defineProps<{ item: AgendaItem, entry?: AgendaEntry }>()
const emit = defineEmits<{ edit: [item: AgendaItem], select: [id: string] }>()
const schedule = useScheduleStore()
const studio = useStudioStore()
const stage = useStageStore()
const deleting = ref(false)
const error = ref('')
const moving = ref<AgendaSlot>()
const operation = ref('move')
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
function canRetry(run: AgendaRun) {
  return !props.item.done && recent.value.has(run.id) && ['failed', 'cancelled', 'uncertain'].includes(run.status)
    && props.item.actions.some(action => action.id === run.actionId && action.revision === run.revision)
    && !runs.value.some(other => other.key === run.key && other.attempt > run.attempt)
}
const editableOccurrence = computed(() => props.entry && !props.entry.status && !props.item.done && props.item.schedule.repeat)
function permission(value: unknown) {
  return { ...value as PermissionView, status: 'pending' } as PermissionView
}
function when(value?: string) { return value && new Date(value).toLocaleString() }

async function perform(task: () => Promise<unknown>) {
  if (loading.value) return
  error.value = ''
  loading.value = true
  try { await task() } catch (cause) { error.value = String(cause) }
  finally { loading.value = false }
}
function change(kind: string, fields: Record<string, unknown> = {}) {
  void perform(async () => {
    await schedule.command(kind, props.item, fields)
    moving.value = undefined
  })
}
function toggle(action: AgendaAction) {
  const item = { ...props.item, actions: props.item.actions.map(current => current.id === action.id ? { ...current, enabled: !current.enabled } : current) }
  void perform(() => schedule.command('save', item))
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
function proposeDeadline(run: AgendaRun) {
  const item = newItem({ text: tr('准备申请材料'), source: { kind: 'agenda', ref: run.id }, parentId: props.item.id, due: run.deadline })
  item.description = [run.summary, run.link].filter(Boolean).join('\n')
  emit('edit', item)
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
      <button v-if="editableOccurrence" @click="moving = { ...slot }">{{ tr('改期') }}</button>
      <button v-if="editableOccurrence" @click="change('occurrence', { position: entry?.position, operation: 'skip' })">{{ tr('跳过本次') }}</button>
      <button @click="emit('edit', item)">{{ item.schedule.repeat ? tr('编辑整组') : tr('编辑') }}</button>
      <button v-if="item.schedule.repeat && !item.done" @click="change('complete')">{{ tr('结束重复') }}</button>
      <button @click="emit('edit', newItem({ parentId: item.id }))">{{ tr('添加子事项') }}</button>
      <button class="danger" @click="deleting ? change('delete') : deleting = true">{{ deleting ? tr('确认删除') : tr('删除') }}</button>
      <button v-if="deleting" @click="deleting = false">{{ tr('取消') }}</button>
    </div>
    <section v-if="moving" class="content">
      <SlotFields v-model="moving" />
      <div class="row">
        <select v-model="operation" :aria-label="tr('改期范围')">
          <option value="move">{{ tr('仅本次') }}</option>
          <option v-if="item.schedule.repeat !== 'after'" value="future">{{ tr('本次及以后') }}</option>
        </select>
        <button class="primary" @click="change('occurrence', { position: entry?.position, operation, slot: moving })">{{ tr('保存改期') }}</button>
        <button @click="moving = undefined">{{ tr('取消') }}</button>
      </div>
    </section>
    <div v-if="children.length" class="row">
      <button v-for="child in children" :key="child.id" :disabled="child.done" @click="emit('select', child.id)">
        {{ child.done ? '✓' : '○' }} {{ child.title }}
      </button>
    </div>
    <template v-if="!item.done">
      <section v-for="action in item.actions" :key="action.id" class="action">
        <div class="row">
          <strong>{{ action.name }}</strong>
          <button v-if="action.executorKind !== 'reminder'" :disabled="loading || schedule.busy" @click="change('run', { actionId: action.id })">
            {{ action.watch ? tr('立即检查') : tr('立即运行') }}
          </button>
          <button :disabled="loading || schedule.busy" @click="toggle(action)">{{ action.enabled ? tr('暂停') : tr('启用') }}</button>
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
        <button v-if="run.status === 'running'" class="danger" @click="perform(() => dispatchCommand('schedule.run.cancel', { runId: run.id }))">{{ tr('中止') }}</button>
      </div>
      <PermissionCard v-for="(request, id) in run.status === 'running' ? run.approvals : undefined" :key="id" :thread-id="run.threadId || ''" :turn-id="request.turnId" :permission="permission(request.permission)" />
      <pre v-if="run.summary">{{ run.summary }}</pre>
      <p v-if="run.error && run.error !== run.summary" class="danger">{{ run.error }}</p>
      <div class="row">
        <a v-if="run.link && /^https?:\/\//.test(run.link)" :href="run.link" target="_blank" rel="noopener noreferrer">{{ tr('查看原文') }}</a>
        <button v-if="run.deadline && run.changed && !children.some(child => child.source?.ref === run.id)" @click="proposeDeadline(run)">{{ tr('安排截止日 {0}', [run.deadline]) }}</button>
        <button v-if="run.status === 'uncertain' && recent.has(run.id)" @click="change('verify', { runId: run.id })">{{ tr('已核实') }}</button>
        <button v-if="canRetry(run)"
          @click="change('retry', { actionId: run.actionId, runId: run.id, operation: run.status === 'uncertain' ? 'confirmed' : '' })">{{ run.status === 'uncertain' ? tr('确认未执行，重试') : tr('重试') }}</button>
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
