<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  Bell,
  Bot,
  Calendar,
  Check,
  ChevronLeft,
  ChevronRight,
  Eye,
  Flag,
  GitCommitHorizontal,
  Hash,
  ListChecks,
  Pause,
  Pencil,
  Play,
  Plus,
  Radar,
  Repeat,
  RotateCcw,
  Sparkles,
  Square,
  Terminal,
  Trash2,
  X,
} from 'lucide-vue-next'
import { t as tr, useI18n } from '@/i18n'
import { renderMarkdown } from '@/kernel/markdown'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type { AgendaAction, AgendaEntry, AgendaItem, AgendaRun, AgendaSlot } from '@/kernel/journal.generated'
import type { PermissionView, ScheduledRun } from '@/kernel/types'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import PermissionCard from '@/thread/PermissionCard.vue'
import JobEditor from './JobEditor.vue'
import PriorityCheck from './PriorityCheck.vue'
import {
  addDaysKey,
  formatSlotLabel,
  localZone,
  newAction,
  newItem,
  normalizePriority,
  PRIORITY_META,
  type AgendaPriority,
} from './planning'

const props = defineProps<{
  item: AgendaItem
  entry?: AgendaEntry
  todayKey: string
  isMobile?: boolean
  showClose?: boolean
}>()

const emit = defineEmits<{
  select: [id: string]
  close: []
  deleted: [id: string]
  toggleComplete: [item: AgendaItem, entry?: AgendaEntry]
  aiBreakdown: [item: AgendaItem]
  discuss: [text: string]
  toast: [message: string]
}>()

const { locale } = useI18n()
const schedule = useScheduleStore()
const studio = useStudioStore()
const stage = useStageStore()

let titleBase = props.item.title
let descBase = props.item.description || ''
let dateBase = ''
let initialDate = ''
let actionBase = ''
let saveSerial = 0
const titleDraft = ref(props.item.title)
const descDraft = ref(props.item.description || '')
const descMode = ref<'edit' | 'preview'>(props.item.description ? 'preview' : 'edit')
const titleEl = ref<HTMLTextAreaElement | null>(null)
const descEl = ref<HTMLTextAreaElement | null>(null)

const savingStatus = ref<'' | 'saving' | 'saved'>('')
const error = ref('')
const textConflict = ref<'title' | 'description'>()
const deleting = ref(false)
const datePopoverOpen = ref(false)
const prioPopoverOpen = ref(false)
const tagInputOpen = ref(false)
const newTag = ref('')
const newSubtaskTitle = ref('')

// Date / repeat / occurrence editor state inside popover
const slotDraft = ref<AgendaSlot>({ ...(props.entry?.slot || props.item.schedule.slot) })
const allDayDraft = ref(Boolean((slotDraft.value.start || slotDraft.value.due)?.length === 10))
const repeatDraft = ref(props.item.schedule.repeat || '')
const everyDraft = ref(props.item.schedule.every || 1)
const tzDraft = ref(props.item.schedule.timezone || localZone)
const moveScope = ref<'all' | 'move' | 'future'>('all')

// Action inline editor state
const editingActionIndex = ref<number | null>(null)
const actionDraft = ref<AgendaAction | null>(null)

// Run history state
const earlier = ref<AgendaRun[]>([])
const retryable = ref<Record<string, boolean>>({})
const legacy = ref<ScheduledRun[]>([])
const before = ref<number>()
const loading = ref(false)
const result = ref<{ id: string; body: string }>()

const runLabels: Record<string, string> = {
  running: '运行中',
  succeeded: '执行成功',
  failed: '失败',
  cancelled: '已中止',
  skipped: '已跳过',
  uncertain: '待核实',
  verified: '已核实',
}
const sources: Record<string, string> = { scratch: '随记', learn: '白板', thread: '对话', canvas: '画布', agenda: '日程' }
const repeats: Record<string, string> = { '': '不重复', daily: '每天', weekly: '每周', monthly: '每月', after: '完成后按天' }

const activeSlot = computed(() => props.entry?.slot || props.item.schedule.slot)
const slotLabel = computed(() => formatSlotLabel(activeSlot.value, props.todayKey, locale.value))
const isRepeatingOccurrence = computed(() => Boolean(props.entry && props.item.schedule.repeat && !props.item.done && !props.entry.status))
const actions = computed(() => props.item.actions || [])
const children = computed(() => schedule.items.filter(child => child.parentId === props.item.id))
const completedChildren = computed(() => children.value.filter(c => c.done).length)
const parentItem = computed(() => (props.item.parentId ? schedule.agenda.items[props.item.parentId] : undefined))
const renderedDesc = computed(() => renderMarkdown(descDraft.value))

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

function dateVersion() {
  return JSON.stringify([props.item.schedule, props.item.series, props.entry?.position, props.entry?.slot, props.entry?.status])
}

function dateInput() {
  return JSON.stringify([slotDraft.value, repeatDraft.value, everyDraft.value, tzDraft.value, moveScope.value])
}

function conflict(latest?: string) {
  savingStatus.value = ''
  error.value = tr('另一端已修改，草稿已保留。请核对最新内容') + (latest === undefined ? '' : ' · ' + latest)
}

function reviewText(useServer: boolean) {
  if (textConflict.value === 'title') {
    titleBase = props.item.title
    if (useServer) titleDraft.value = titleBase
    else titleEl.value?.focus()
  } else {
    descBase = props.item.description || ''
    if (useServer) descDraft.value = descBase
    else descEl.value?.focus()
  }
  textConflict.value = undefined
}

function syncSlotPopover() {
  const current = props.entry?.slot || props.item.schedule.slot
  slotDraft.value = { start: current.start || '', end: current.end || '', due: current.due || '' }
  allDayDraft.value = Boolean((current.start || current.due)?.length === 10)
  repeatDraft.value = props.item.schedule.repeat || ''
  everyDraft.value = props.item.schedule.every || 1
  tzDraft.value = props.item.schedule.timezone || localZone
  moveScope.value = isRepeatingOccurrence.value ? 'move' : 'all'
  dateBase = dateVersion()
  initialDate = dateInput()
}

watch(() => props.item.id, () => {
  saveSerial++
  textConflict.value = undefined
  savingStatus.value = ''
  titleBase = props.item.title
  descBase = props.item.description || ''
  titleDraft.value = props.item.title
  descDraft.value = props.item.description || ''
  descMode.value = props.item.description ? 'preview' : 'edit'
  error.value = ''
  deleting.value = false
  datePopoverOpen.value = false
  prioPopoverOpen.value = false
  tagInputOpen.value = false
  editingActionIndex.value = null
  actionDraft.value = null
  earlier.value = []
  retryable.value = {}
  legacy.value = []
  before.value = undefined
  result.value = undefined
  syncSlotPopover()
})

watch(() => [props.item.version, props.entry?.position], () => {
  if (titleDraft.value === titleBase && (typeof document === 'undefined' || document.activeElement !== titleEl.value)) {
    titleDraft.value = titleBase = props.item.title
  }
  if (descDraft.value === descBase && (typeof document === 'undefined' || document.activeElement !== descEl.value)) {
    descDraft.value = descBase = props.item.description || ''
  }
  if (!datePopoverOpen.value) syncSlotPopover()
})

function cloneItem(item: AgendaItem): AgendaItem {
  const copy = JSON.parse(JSON.stringify(item)) as AgendaItem
  copy.actions = copy.actions || []
  copy.tags = copy.tags || []
  return copy
}

function cleanActionNumbers(item: AgendaItem): AgendaItem {
  return JSON.parse(JSON.stringify(item, (key, value) =>
    value === '' && ['offsetMinutes', 'intervalSec', 'keepRecentThreads', 'graceMinutes', 'every'].includes(key) ? undefined : value,
  ))
}

async function saveMutated(mutate: (draft: AgendaItem) => void, message?: string) {
  error.value = ''
  const serial = ++saveSerial
  const id = props.item.id
  savingStatus.value = 'saving'
  try {
    const receipt = await schedule.command('save', props.item, {}, base => {
      const draft = cloneItem(base)
      mutate(draft)
      return cleanActionNumbers(draft)
    })
    if (id !== props.item.id) return
    if (receipt && serial === saveSerial) {
      savingStatus.value = 'saved'
      if (message) emit('toast', message)
      setTimeout(() => { if (serial === saveSerial && savingStatus.value === 'saved') savingStatus.value = '' }, 1400)
    }
    return receipt
  } catch (cause) {
    if (id !== props.item.id) return
    savingStatus.value = ''
    error.value = extractErrorMessage(cause, String(cause))
  }
}

async function commitTitle() {
  const trimmed = titleDraft.value.trim()
  if (!trimmed || trimmed === titleBase || trimmed === props.item.title) {
    titleDraft.value = titleBase = props.item.title
    return
  }
  if (props.item.title !== titleBase) {
    textConflict.value = 'title'
    return
  }
  if (await saveMutated(d => { d.title = trimmed })) titleBase = trimmed
}

async function commitDesc() {
  const value = descDraft.value
  const current = props.item.description || ''
  if (value === descBase || value === current) {
    descDraft.value = descBase = current
    return
  }
  if (current !== descBase) {
    textConflict.value = 'description'
    return
  }
  if (await saveMutated(d => { d.description = value })) descBase = value
}

function setOwner(owner: string) {
  if (props.item.owner === owner && !schedule.busy) return
  void saveMutated(d => { d.owner = owner })
}

function setPriority(priority: AgendaPriority) {
  prioPopoverOpen.value = false
  if (normalizePriority(props.item.priority) === priority && !schedule.busy) return
  void saveMutated(d => { d.priority = priority })
}

function addTag() {
  const clean = newTag.value.replace(/^#/, '').trim()
  newTag.value = ''
  tagInputOpen.value = false
  if (!clean) return
  const existing = props.item.tags || []
  if (existing.includes(clean)) return
  void saveMutated(d => { d.tags = [...new Set([...d.tags!, clean])] })
}

function removeTag(tag: string) {
  void saveMutated(d => { d.tags = d.tags!.filter(t => t !== tag) })
}

function applyPresetDate(dayKey: string) {
  const timePart = (slotDraft.value.start || '').length > 10 ? slotDraft.value.start!.slice(10) : ''
  const endTime = (slotDraft.value.end || '').length > 10 ? slotDraft.value.end!.slice(10) : ''
  slotDraft.value.start = dayKey + timePart
  if (slotDraft.value.end) slotDraft.value.end = dayKey + endTime
  allDayDraft.value = !timePart
}

function toggleAllDay() {
  const setMode = (val: string | undefined, fallback: string) => {
    if (!val) return ''
    return allDayDraft.value ? val.slice(0, 10) : val.slice(0, 10) + fallback
  }
  slotDraft.value.start = setMode(slotDraft.value.start, 'T09:00')
  slotDraft.value.end = setMode(slotDraft.value.end, 'T10:00')
  if (slotDraft.value.due) slotDraft.value.due = setMode(slotDraft.value.due, 'T17:00')
}

async function saveSchedulePopover() {
  if (dateInput() === initialDate) {
    datePopoverOpen.value = false
    return
  }
  if (dateVersion() !== dateBase) return conflict(slotLabel.value)
  const cleanedSlot: AgendaSlot = {
    ...(slotDraft.value.start ? { start: slotDraft.value.start } : {}),
    ...(slotDraft.value.end ? { end: slotDraft.value.end } : {}),
    ...(slotDraft.value.due ? { due: slotDraft.value.due } : {}),
  }
  if (isRepeatingOccurrence.value && (moveScope.value === 'move' || moveScope.value === 'future') && props.entry) {
    error.value = ''
    try {
      await schedule.command('occurrence', props.item, {
        position: props.entry.position,
        operation: moveScope.value,
        slot: cleanedSlot,
      })
      datePopoverOpen.value = false
      emit('toast', moveScope.value === 'move' ? tr('已改期本次安排') : tr('已更新本次及后续安排'))
    } catch (cause) {
      error.value = extractErrorMessage(cause, String(cause))
    }
    return
  }
  const receipt = await saveMutated(d => {
    d.schedule = {
      slot: cleanedSlot,
      timezone: tzDraft.value.trim() || localZone,
      repeat: repeatDraft.value,
      every: repeatDraft.value ? Math.max(1, Number(everyDraft.value) || 1) : 1,
    }
  }, tr('已更新时间安排'))
  if (receipt) datePopoverOpen.value = false
}

async function clearSchedule() {
  if (dateVersion() !== dateBase) return conflict(slotLabel.value)
  const receipt = await saveMutated(d => {
    d.schedule = { slot: {}, timezone: d.schedule.timezone || localZone, repeat: '', every: 1 }
  }, tr('已清除时间'))
  if (receipt) datePopoverOpen.value = false
}

async function skipOccurrence() {
  if (dateVersion() !== dateBase) return conflict(slotLabel.value)
  if (!props.entry) return
  error.value = ''
  try {
    await schedule.command('occurrence', props.item, { position: props.entry.position, operation: 'skip' })
    datePopoverOpen.value = false
    emit('toast', tr('已跳过本次安排'))
  } catch (cause) {
    error.value = extractErrorMessage(cause, String(cause))
  }
}

async function addSubtask() {
  const title = newSubtaskTitle.value.trim()
  if (!title || schedule.busy) return
  error.value = ''
  try {
    const child = newItem({ text: title, parentId: props.item.id })
    child.source = { kind: 'agenda', ref: props.item.id }
    const receipt = await schedule.command('save', child)
    if (receipt) newSubtaskTitle.value = ''
  } catch (cause) {
    error.value = extractErrorMessage(cause, String(cause))
  }
}

function toggleChild(child: AgendaItem) {
  emit('toggleComplete', child)
}

async function confirmDelete() {
  error.value = ''
  try {
    const receipt = await schedule.command('delete', props.item)
    if (receipt) {
      deleting.value = false
      emit('deleted', props.item.id)
    }
  } catch (cause) {
    error.value = extractErrorMessage(cause, String(cause))
    deleting.value = false
  }
}

// Actions management
function startAddAction(kind: 'reminder' | 'agent_turn' | 'command') {
  const act = newAction(kind, props.item.schedule.slot, studio.activeWorkspaceId)
  if (kind === 'command') act.payload = { mode: 'shell' }
  editingActionIndex.value = -1
  actionDraft.value = act
}

function startEditAction(index: number) {
  if (editingActionIndex.value === index) {
    editingActionIndex.value = null
    actionDraft.value = null
    return
  }
  actionBase = JSON.stringify(actions.value[index])
  editingActionIndex.value = index
  actionDraft.value = JSON.parse(JSON.stringify(actions.value[index])) as AgendaAction
}

async function saveActionDraft() {
  if (!actionDraft.value) return
  const draftAct = actionDraft.value
  const idx = editingActionIndex.value
  if (idx !== null && idx >= 0) {
    if (actionBase !== JSON.stringify(actions.value[idx])) return conflict()
    if (actionBase === JSON.stringify(draftAct)) {
      editingActionIndex.value = actionDraft.value = null
      return
    }
  }
  const receipt = await saveMutated(d => {
    if (idx === -1 || idx === null) d.actions.push(draftAct)
    else d.actions.splice(idx, 1, draftAct)
  }, tr('已保存动作配置'))
  if (receipt) {
    editingActionIndex.value = null
    actionDraft.value = null
  }
}

async function removeAction(index: number) {
  const receipt = await saveMutated(d => {
    d.actions.splice(index, 1)
  }, tr('已移除动作'))
  if (receipt && editingActionIndex.value === index) {
    editingActionIndex.value = null
    actionDraft.value = null
  }
}

async function toggleActionEnabled(index: number) {
  await saveMutated(d => {
    if (d.actions[index]) d.actions[index].enabled = !d.actions[index].enabled
  })
}

async function runActionNow(actionId: string) {
  error.value = ''
  try {
    await schedule.command('run', props.item, { actionId })
    emit('toast', tr('已触发执行'))
  } catch (cause) {
    error.value = extractErrorMessage(cause, String(cause))
  }
}

function actionIcon(action: AgendaAction) {
  if (action.watch) return Radar
  if (action.executorKind === 'reminder') return Bell
  if (action.executorKind === 'agent_turn') return Bot
  const payload = action.payload as { mode?: string } | undefined
  return payload?.mode === 'workspace_snapshot' ? GitCommitHorizontal : Terminal
}

// Run history & results
function permission(value: unknown) {
  return { ...(value as PermissionView), status: 'pending' } as PermissionView
}

function when(value?: string) {
  return value ? new Date(value).toLocaleString(locale.value) : ''
}

function canRetry(run: AgendaRun) {
  if (props.item.done || props.item.deleted || !actions.value.some(a => a.id === run.actionId && a.revision === run.revision)) return false
  if (runs.value.some(r => r.key === run.key && r.attempt > run.attempt)) return false
  if (!recent.value.has(run.id)) return retryable.value[run.id] === true
  return run.status === 'failed' || run.status === 'cancelled' || run.status === 'uncertain'
}

async function perform(task: () => Promise<unknown>) {
  if (loading.value) return
  error.value = ''
  loading.value = true
  try {
    await task()
  } catch (cause) {
    error.value = extractErrorMessage(cause, String(cause))
  } finally {
    loading.value = false
  }
}

function loadMore() {
  void perform(async () => {
    const id = props.item.id
    const count = runs.value.length
    do {
      const data = await apiGet<{ runs: AgendaRun[]; before: number; retryable?: Record<string, boolean> }>(
        '/api/query/agenda/history?id=' + encodeURIComponent(props.item.id) + '&before=' + (before.value || 0),
      )
      if (id !== props.item.id) return
      Object.assign(retryable.value, data.retryable)
      earlier.value.push(...data.runs)
      before.value = data.before
    } while (before.value && runs.value.length === count)
  })
}

function loadLegacy() {
  void perform(async () => {
    const data = await apiGet<{ runs: ScheduledRun[] }>(
      '/api/query/schedule/runs?limit=50&jobId=' + encodeURIComponent(props.item.legacyId!),
    )
    legacy.value = data.runs
  })
}

function openResult(run: AgendaRun) {
  if (result.value?.id === run.id) {
    result.value = undefined
    return
  }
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

function cancelRun(runId: string) {
  void perform(() => dispatchCommand('schedule.run.cancel', { runId }))
}

function verifyRun(runId: string) {
  void perform(() => schedule.command('verify', props.item, { runId }))
}

function retryRun(run: AgendaRun) {
  void perform(() => schedule.command('retry', props.item, {
    actionId: run.actionId,
    runId: run.id,
    operation: run.status === 'uncertain' ? 'confirmed' : '',
  }))
}

async function proposeDeadline(run: AgendaRun) {
  if (!run.deadline) return
  const child = newItem({
    text: `${props.item.title} · ${tr('截止')}`,
    due: run.deadline,
    parentId: props.item.id,
    source: { kind: 'agenda', ref: run.id },
  })
  try {
    const receipt = await schedule.command('save', child)
    if (receipt) emit('toast', tr('已添加截止日子事项'))
  } catch (cause) {
    error.value = extractErrorMessage(cause, String(cause))
  }
}

function discuss(run: AgendaRun) {
  emit('discuss', [props.item.title, run.summary, run.link].filter(Boolean).join('\n'))
}

function followSource() {
  const source = props.item.source
  if (!source) return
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
  <aside class="sch-inspector" :aria-label="tr('事项详情')" @click="datePopoverOpen = false; prioPopoverOpen = false">
    <div class="sch-insp-top" @click.stop>
      <div class="sch-insp-top-left">
        <button v-if="isMobile" type="button" class="sch-ghost-btn" @click="emit('close')">
          <ChevronLeft :size="16" />
          <span>{{ tr('返回') }}</span>
        </button>

        <PriorityCheck
          :priority="item.priority"
          :completed="item.done || entry?.status === 'done'"
          :disabled="schedule.busy"
          @toggle="emit('toggleComplete', item, entry)"
        />

        <div class="sch-rel">
          <button
            type="button"
            class="sch-date-trigger"
            :class="{ active: Boolean(slotLabel) }"
            @click="syncSlotPopover(); datePopoverOpen = !datePopoverOpen; prioPopoverOpen = false"
          >
            <Calendar :size="14" />
            <span>{{ slotLabel || tr('设置时间') }}</span>
          </button>

          <div v-if="datePopoverOpen" class="sch-popover sch-popover-schedule">
            <div class="sch-preset-row">
              <button type="button" class="sch-preset-btn" @click="applyPresetDate(todayKey)">{{ tr('今天') }}</button>
              <button type="button" class="sch-preset-btn" @click="applyPresetDate(addDaysKey(todayKey, 1))">{{ tr('明天') }}</button>
              <button type="button" class="sch-preset-btn" @click="applyPresetDate(addDaysKey(todayKey, 7))">{{ tr('下周') }}</button>
            </div>

            <div class="sch-pop-grid">
              <label class="sch-pop-field">
                <span>{{ tr('开始') }}</span>
                <input v-model="slotDraft.start" :type="allDayDraft ? 'date' : 'datetime-local'" />
              </label>
              <label class="sch-pop-field">
                <span>{{ tr('结束') }}</span>
                <input v-model="slotDraft.end" :type="allDayDraft ? 'date' : 'datetime-local'" :min="slotDraft.start" />
              </label>
              <label class="sch-pop-field">
                <span>{{ tr('截止') }}</span>
                <input v-model="slotDraft.due" :type="allDayDraft ? 'date' : 'datetime-local'" />
              </label>
            </div>

            <label class="sch-check-inline">
              <input v-model="allDayDraft" type="checkbox" @change="toggleAllDay" />
              <span>{{ tr('全天事项') }}</span>
            </label>

            <div v-if="isRepeatingOccurrence" class="sch-pop-field">
              <span>{{ tr('改期范围') }}</span>
              <select v-model="moveScope">
                <option value="move">{{ tr('仅本次安排') }}</option>
                <option v-if="item.schedule.repeat !== 'after'" value="future">{{ tr('本次及以后') }}</option>
                <option value="all">{{ tr('修改整组重复规则') }}</option>
              </select>
            </div>

            <div v-if="!isRepeatingOccurrence || moveScope === 'all'" class="sch-pop-grid two">
              <label class="sch-pop-field">
                <span>{{ tr('重复') }}</span>
                <select v-model="repeatDraft">
                  <option value="">{{ tr('不重复') }}</option>
                  <option value="daily">{{ tr('按天') }}</option>
                  <option value="weekly">{{ tr('按周') }}</option>
                  <option value="monthly">{{ tr('按月') }}</option>
                  <option value="after">{{ tr('完成后按天') }}</option>
                </select>
              </label>
              <label v-if="repeatDraft" class="sch-pop-field">
                <span>{{ tr('间隔') }}</span>
                <input v-model.number="everyDraft" type="number" min="1" max="365" />
              </label>
              <label v-else class="sch-pop-field">
                <span>{{ tr('时区') }}</span>
                <input v-model.trim="tzDraft" />
              </label>
            </div>

            <div class="sch-pop-foot">
              <button type="button" class="sch-ghost-btn danger" @click="clearSchedule">{{ tr('清除') }}</button>
              <button v-if="isRepeatingOccurrence" type="button" class="sch-ghost-btn" @click="skipOccurrence">{{ tr('跳过本次') }}</button>
              <button type="button" class="sch-primary-btn sm" :disabled="schedule.busy" @click="saveSchedulePopover">{{ tr('保存') }}</button>
            </div>
          </div>
        </div>
      </div>

      <div class="sch-insp-top-right">
        <span v-if="savingStatus === 'saving'" class="sch-save-hint">{{ tr('保存中') }}</span>
        <span v-else-if="savingStatus === 'saved'" class="sch-save-hint ok">{{ tr('已保存') }}</span>

        <div class="sch-rel">
          <button
            type="button"
            class="sch-icon-btn"
            :style="{ color: PRIORITY_META[normalizePriority(item.priority)].colorVar }"
            :title="tr(PRIORITY_META[normalizePriority(item.priority)].label)"
            @click="prioPopoverOpen = !prioPopoverOpen; datePopoverOpen = false"
          >
            <Flag :size="15" />
          </button>
          <div v-if="prioPopoverOpen" class="sch-popover sch-popover-prio">
            <button
              v-for="p in ([3, 2, 1, 0] as AgendaPriority[])"
              :key="p"
              type="button"
              class="sch-pop-item"
              :class="{ active: normalizePriority(item.priority) === p }"
              @click="setPriority(p)"
            >
              <Flag :size="13" :style="{ color: PRIORITY_META[p].colorVar }" />
              <span>{{ tr(PRIORITY_META[p].label) }}</span>
              <Check v-if="normalizePriority(item.priority) === p" :size="13" class="sch-check-mark" />
            </button>
          </div>
        </div>

        <button
          type="button"
          class="sch-icon-btn ai"
          :title="tr('让小明拆解子任务或优化排期')"
          @click="emit('aiBreakdown', item)"
        >
          <Sparkles :size="15" />
        </button>

        <template v-if="deleting">
          <button type="button" class="sch-danger-pill" :disabled="schedule.busy" @click="confirmDelete">{{ tr('确认删除') }}</button>
          <button type="button" class="sch-ghost-btn" @click="deleting = false">{{ tr('取消') }}</button>
        </template>
        <button v-else type="button" class="sch-icon-btn danger-hover" :title="tr('删除事项')" @click="deleting = true">
          <Trash2 :size="15" />
        </button>

        <button v-if="showClose && !isMobile" type="button" class="sch-icon-btn" :aria-label="tr('关闭详情')" @click="emit('close')">
          <X :size="16" />
        </button>
      </div>
    </div>

    <div class="sch-insp-scroll">
      <p v-if="error" class="sch-error-inline" role="alert">{{ error }}</p>
      <div v-if="textConflict" class="sch-error-inline" role="alert">
        <p>{{ tr('另一端已修改，草稿已保留。请核对最新内容') }}</p>
        <p>{{ textConflict === 'title' ? item.title : item.description }}</p>
        <button class="sch-ghost-btn sm" type="button" @click="reviewText(true)">{{ tr('采用最新内容') }}</button>
        <button class="sch-ghost-btn sm" type="button" @click="reviewText(false)">{{ tr('已核对，继续编辑') }}</button>
      </div>

      <textarea
        ref="titleEl"
        v-model="titleDraft"
        rows="1"
        maxlength="240"
        class="sch-title-edit"
        :class="{ done: item.done }"
        :placeholder="tr('事项标题')"
        @blur="commitTitle"
        @keydown.enter.prevent="($event.target as HTMLTextAreaElement).blur()"
      />

      <div class="sch-meta-strip">
        <div class="sch-seg-owner" role="group" :aria-label="tr('负责人')">
          <button type="button" :class="{ active: item.owner === 'me' }" @click="setOwner('me')">{{ tr('我') }}</button>
          <button type="button" :class="{ active: item.owner === 'shared' }" @click="setOwner('shared')">{{ tr('共同') }}</button>
          <button type="button" :class="{ active: item.owner === 'assistant' }" @click="setOwner('assistant')">{{ tr('小明') }}</button>
        </div>

        <span v-if="item.schedule.repeat" class="sch-chip">
          <Repeat :size="11" />
          {{ item.schedule.every && item.schedule.every > 1 ? tr('每 {0} ', [item.schedule.every]) : '' }}{{ tr(repeats[item.schedule.repeat] || item.schedule.repeat) }}
        </span>

        <button
          v-if="item.source?.ref && item.source.kind !== 'agenda'"
          type="button"
          class="sch-chip clickable"
          @click="followSource"
        >
          {{ tr('来源') }} · {{ tr(sources[item.source.kind] || item.source.kind) }}
        </button>

        <button
          v-if="parentItem"
          type="button"
          class="sch-chip clickable"
          @click="emit('select', parentItem.id)"
        >
          {{ tr('父事项') }} · {{ parentItem.title }}
        </button>
      </div>

      <!-- Description -->
      <section class="sch-section">
        <div class="sch-section-head">
          <span>{{ tr('说明与完成条件') }}</span>
          <button
            type="button"
            class="sch-icon-btn sm"
            :title="descMode === 'edit' ? tr('预览') : tr('编辑')"
            @click="descMode = descMode === 'edit' ? 'preview' : 'edit'"
          >
            <Eye v-if="descMode === 'edit'" :size="14" />
            <Pencil v-else :size="14" />
          </button>
        </div>

        <textarea
          v-if="descMode === 'edit'"
          ref="descEl"
          v-model="descDraft"
          rows="3"
          class="sch-desc-edit"
          :placeholder="tr('补充背景、参考链接或完成条件，支持 Markdown...')"
          @blur="commitDesc"
        />
        <div
          v-else
          class="sch-desc-preview"
          @click="descMode = 'edit'"
          v-html="renderedDesc || `<span class='sch-muted'>${tr('点击添加说明...')}</span>`"
        />
      </section>

      <!-- Tags -->
      <section class="sch-section">
        <div class="sch-section-head">
          <span><Hash :size="12" />{{ tr('标签') }}</span>
        </div>
        <div class="sch-tags-wrap">
          <button
            v-for="tag in (item.tags || [])"
            :key="tag"
            type="button"
            class="sch-chip clickable"
            :title="tr('点击移除标签')"
            @click="removeTag(tag)"
          >
            #{{ tag }} <X :size="11" />
          </button>
          <form v-if="tagInputOpen" class="sch-inline-tag-form" @submit.prevent="addTag">
            <input
              v-model="newTag"
              autofocus
              maxlength="32"
              :placeholder="tr('标签名')"
              @blur="addTag"
              @keydown.esc="tagInputOpen = false; newTag = ''"
            />
          </form>
          <button v-else type="button" class="sch-ghost-btn sm" @click="tagInputOpen = true">
            <Plus :size="12" />{{ tr('标签') }}
          </button>
        </div>
      </section>

      <!-- Subtasks -->
      <section class="sch-section">
        <div class="sch-section-head">
          <span>
            <ListChecks :size="13" />
            {{ tr('子事项') }}
            <em v-if="children.length" class="sch-num">{{ completedChildren }}/{{ children.length }}</em>
          </span>
          <button type="button" class="sch-ai-mini" @click="emit('aiBreakdown', item)">
            <Sparkles :size="12" />{{ tr('AI 拆解') }}
          </button>
        </div>

        <div v-if="children.length" class="sch-progress-track">
          <div class="sch-progress-fill" :style="{ width: `${Math.round((completedChildren / children.length) * 100)}%` }" />
        </div>

        <div v-for="child in children" :key="child.id" class="sch-sub-row">
          <PriorityCheck :priority="child.priority" :completed="child.done" size="sm" @toggle="toggleChild(child)" />
          <button type="button" class="sch-sub-title" :class="{ done: child.done }" @click="emit('select', child.id)">
            <span>{{ child.title }}</span>
            <ChevronRight :size="13" />
          </button>
        </div>

        <form class="sch-sub-add" @submit.prevent="addSubtask">
          <Plus :size="14" />
          <input v-model="newSubtaskTitle" maxlength="200" :placeholder="tr('添加子事项，回车创建')" />
        </form>
      </section>

      <!-- Automation Actions -->
      <section v-if="!item.done" class="sch-section">
        <div class="sch-section-head">
          <span><Bot :size="13" />{{ tr('提醒与 AI 自动化动作') }}</span>
          <div class="sch-section-actions">
            <button type="button" class="sch-ghost-btn sm" @click="startAddAction('reminder')">
              <Bell :size="12" />{{ tr('提醒') }}
            </button>
            <button type="button" class="sch-ghost-btn sm ai" @click="startAddAction('agent_turn')">
              <Sparkles :size="12" />{{ tr('AI 动作') }}
            </button>
          </div>
        </div>

        <div v-for="(action, idx) in actions" :key="action.id || idx" class="sch-action-card">
          <div class="sch-action-head">
            <span class="sch-action-name">
              <component :is="actionIcon(action)" :size="14" />
              <strong>{{ action.name || item.title }}</strong>
            </span>
            <div class="sch-action-btns">
              <button
                v-if="action.executorKind !== 'reminder'"
                type="button"
                class="sch-ghost-btn sm"
                :disabled="schedule.busy"
                @click="runActionNow(action.id)"
              >
                <Play :size="12" />{{ action.watch ? tr('立即检查') : tr('运行') }}
              </button>
              <button type="button" class="sch-ghost-btn sm" :disabled="schedule.busy" @click="toggleActionEnabled(idx)">
                <Pause v-if="action.enabled" :size="12" />
                <Play v-else :size="12" />
                {{ action.enabled ? tr('暂停') : tr('启用') }}
              </button>
              <button type="button" class="sch-icon-btn sm" :title="tr('编辑动作')" @click="startEditAction(idx)">
                <Pencil :size="13" />
              </button>
            </div>
          </div>

          <small class="sch-action-meta">
            {{ !action.enabled
              ? tr('已停用')
              : action.nextAt
                ? tr('下次触发 {0}', [when(action.nextAt)])
                : tr('未计算到下次触发时间，请检查事项时间') }}
          </small>
          <small v-if="action.watch" class="sch-action-meta">
            {{ tr('最近成功检查') }} · {{ when(action.lastSuccess) || tr('尚未成功') }}
          </small>

          <div v-if="editingActionIndex === idx && actionDraft" class="sch-action-editor">
            <JobEditor v-model="actionDraft" :slot="item.schedule.slot" :timezone="item.schedule.timezone" />
            <div class="sch-pop-foot">
              <button type="button" class="sch-ghost-btn danger" @click="removeAction(idx)">{{ tr('移除动作') }}</button>
              <button type="button" class="sch-ghost-btn" @click="editingActionIndex = null; actionDraft = null">{{ tr('取消') }}</button>
              <button type="button" class="sch-primary-btn sm" :disabled="schedule.busy" @click="saveActionDraft">{{ tr('保存动作') }}</button>
            </div>
          </div>
        </div>

        <div v-if="editingActionIndex === -1 && actionDraft" class="sch-action-card editing">
          <JobEditor v-model="actionDraft" :slot="item.schedule.slot" :timezone="item.schedule.timezone" />
          <div class="sch-pop-foot">
            <button type="button" class="sch-ghost-btn" @click="editingActionIndex = null; actionDraft = null">{{ tr('取消') }}</button>
            <button type="button" class="sch-primary-btn sm" :disabled="schedule.busy" @click="saveActionDraft">{{ tr('添加动作') }}</button>
          </div>
        </div>
      </section>

      <!-- Run History -->
      <section v-if="runs.length || item.legacyId" class="sch-section">
        <div class="sch-section-head">
          <span>{{ tr('运行记录') }}</span>
        </div>

        <div v-for="run in runs" :key="run.id" class="sch-run-card run">
          <div class="sch-run-head">
            <strong>{{ run.name }}</strong>
            <span class="sch-run-status" :class="run.status">{{ tr(runLabels[run.status] || run.status) }}</span>
            <small>{{ when(run.startedAt) }} · {{ run.trigger === 'scheduled' ? tr('定时') : run.trigger === 'retry' ? tr('重试') : tr('手动') }}</small>
            <small v-if="run.version !== item.version" class="sch-badge subtle">{{ tr('对应旧安排') }}</small>
            <button v-if="run.status === 'running'" type="button" class="sch-ghost-btn sm danger" @click="cancelRun(run.id)">
              <Square :size="11" />{{ tr('中止') }}
            </button>
          </div>

          <PermissionCard
            v-for="(request, id) in run.status === 'running' ? run.approvals : undefined"
            :key="id"
            :thread-id="run.threadId || ''"
            :turn-id="request.turnId"
            :permission="permission(request.permission)"
          />

          <pre v-if="run.summary" class="sch-run-pre">{{ run.summary }}</pre>
          <p v-if="run.error && run.error !== run.summary" class="sch-error-inline">{{ run.error }}</p>

          <div class="sch-run-actions">
            <a v-if="run.link && /^https?:\/\//.test(run.link)" :href="run.link" target="_blank" rel="noopener noreferrer" class="sch-link">{{ tr('查看原文') }}</a>
            <button v-if="run.result" type="button" class="sch-ghost-btn sm" @click="openResult(run)">
              {{ result?.id === run.id ? tr('收起成果') : tr('查看成果') }}
            </button>
            <button v-if="run.summary" type="button" class="sch-ghost-btn sm" @click="discuss(run)">{{ tr('带回对话') }}</button>
            <button
              v-if="run.deadline && run.changed && !children.some(child => child.source?.ref === run.id)"
              type="button"
              class="sch-ghost-btn sm ai"
              @click="proposeDeadline(run)"
            >
              {{ tr('安排截止日 {0}', [run.deadline]) }}
            </button>
            <button v-if="run.status === 'uncertain' && recent.has(run.id)" type="button" class="sch-ghost-btn sm" @click="verifyRun(run.id)">
              {{ tr('已核实') }}
            </button>
            <button v-if="canRetry(run)" type="button" class="sch-ghost-btn sm" @click="retryRun(run)">
              <RotateCcw :size="11" />{{ run.status === 'uncertain' ? tr('确认未执行，重试') : tr('重试') }}
            </button>
          </div>

          <template v-if="result?.id === run.id">
            <pre class="sch-run-pre result">{{ result.body }}</pre>
            <button v-if="studio.activeWorkspace" type="button" class="sch-primary-btn sm" @click="saveToCanvas">
              {{ tr('保存到 {0} 并在画布打开', [studio.activeWorkspace.name]) }}
            </button>
          </template>
        </div>

        <button v-if="runs.length >= 20 && before !== 0" type="button" class="sch-ghost-btn" :disabled="loading" @click="loadMore">
          {{ tr('更早记录') }}
        </button>

        <details v-if="item.legacyId" class="sch-legacy-details" @toggle="!legacy.length && loadLegacy()">
          <summary>{{ tr('迁移前的运行记录') }}</summary>
          <div v-for="record in legacy" :key="record.id" class="sch-run-card run">
            <small>{{ when(record.startedAt) }} · {{ tr(runLabels[record.status] || record.status) }}</small>
            <pre class="sch-run-pre">{{ record.outputSummary || record.errorText }}</pre>
            <p v-if="record.outputSummary && record.errorText !== record.outputSummary" class="sch-error-inline">{{ record.errorText }}</p>
          </div>
          <p v-if="!loading && !legacy.length" class="sch-muted">{{ tr('暂无运行记录') }}</p>
        </details>
      </section>
    </div>
  </aside>
</template>
