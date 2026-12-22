<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ListChecks } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { AgendaEntry, AgendaItem } from '@/kernel/journal.generated'
import { useAuthStore } from '@/stores/auth'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStageStore, type ScheduleSeed } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import { saveUserPrefs } from '@/utils/userPrefs'
import CalendarPane from './schedule/CalendarPane.vue'
import ItemInspector from './schedule/ItemInspector.vue'
import ScheduleSidebar, { type SidebarCounts } from './schedule/ScheduleSidebar.vue'
import TaskListPane, { type AgendaRow } from './schedule/TaskListPane.vue'
import {
  buildAISchedulePrompt,
  conflicts,
  covers,
  dayOf,
  isItemOverdue,
  localZone,
  monthGridDays,
  parseDayKey,
  shiftDay,
  type AgendaPriority,
  type AIScheduleIntent,
  type CalendarSubView,
  type ScheduleSelection,
  type ScheduleSortBy,
} from './schedule/planning'
import './schedule/schedule.css'

const auth = useAuthStore()
const schedule = useScheduleStore()
const stage = useStageStore()
const studio = useStudioStore()

const notifState = ref<NotificationPermission | 'unsupported'>(
  typeof Notification === 'undefined' ? 'unsupported' : Notification.permission,
)
const canEnableNotif = computed(() => notifState.value === 'default')

async function enableDesktopNotif() {
  if (typeof Notification === 'undefined') return
  try {
    const permission = await Notification.requestPermission()
    notifState.value = permission
    saveUserPrefs(auth.user?.username || 'default', { completionNotifications: permission === 'granted' })
  } catch {
    notifState.value = typeof Notification === 'undefined' ? 'unsupported' : Notification.permission
  }
}

const now = ref(new Date())
const todayKey = computed(() => dayOf(now.value))
const selection = ref<ScheduleSelection>({ kind: 'view', id: 'today' })
const sortBy = ref<ScheduleSortBy>('default')
const searchQuery = ref('')
const calSubView = ref<CalendarSubView>('month')
const calCursor = ref(todayKey.value)

const stageEl = ref<HTMLElement | null>(null)
const viewportWidth = ref(typeof window === 'undefined' ? 1280 : window.innerWidth)
const stageWidth = ref(typeof window === 'undefined' ? 1280 : window.innerWidth)
function handleResize() {
  viewportWidth.value = window.innerWidth
  if (stageEl.value && stageEl.value.clientWidth > 0) {
    stageWidth.value = stageEl.value.clientWidth
  } else {
    stageWidth.value = window.innerWidth
  }
}
let resizeObserver: ResizeObserver | undefined
const isMobile = computed(() => studio.isMobile || viewportWidth.value <= 768)
const sidebarDrawerMode = computed(() => isMobile.value || stageWidth.value < 960)
const inspectorOverlayMode = computed(() => isMobile.value || stageWidth.value < 740)
const isCompact = computed(() => sidebarDrawerMode.value)
const sidebarCollapsed = ref(false)
const drawerOpen = ref(false)
const sidebarVisibleInline = computed(() => !sidebarDrawerMode.value && !sidebarCollapsed.value)

const selectedItemId = ref('')
const selectedPosition = ref<number | undefined>(undefined)
const detailSheetOpen = ref(false)
const activeSeed = ref<ScheduleSeed | null>(null)

// Floating feedback toast with optional undo
const toast = ref<{ message: string; undo?: () => Promise<void> } | null>(null)
let toastTimer: ReturnType<typeof setTimeout> | undefined
function showToast(message: string, undo?: () => Promise<void>) {
  clearTimeout(toastTimer)
  toast.value = { message, undo }
  toastTimer = setTimeout(() => { toast.value = null }, 4500)
}
async function runUndo() {
  const fn = toast.value?.undo
  toast.value = null
  clearTimeout(toastTimer)
  if (fn) await fn()
}

const pendingCheck = (id: string) =>
  Boolean(schedule.agenda.runs?.[id]?.some(run =>
    run.status === 'uncertain' || (run.status === 'running' && Object.keys(run.approvals || {}).length),
  ))

const activeEntries = computed(() =>
  schedule.entries.filter(entry => {
    const item = schedule.agenda.items?.[entry.itemId]
    return item && !item.done && !item.deleted && !entry.status
  }),
)

const conflictsSet = computed(() => conflicts(activeEntries.value))

const pendingIds = computed(() => new Set(schedule.items.filter(item => pendingCheck(item.id)).map(item => item.id)))
const pendingCount = computed(() => pendingIds.value.size)

const overdueIds = computed(() =>
  new Set(schedule.items.filter(item => isItemOverdue(item, activeEntries.value, now.value, todayKey.value)).map(item => item.id)),
)

const failedToday = computed(() =>
  schedule.items.filter(item => {
    const latest = schedule.agenda.runs?.[item.id]?.[0]
    return !item.done && latest?.status === 'failed' && dayOf(new Date(latest.finishedAt || latest.startedAt)) === todayKey.value
  }).length,
)

const completedToday = computed(() =>
  schedule.items.filter(item => item.done && dayOf(new Date(item.completedAt || item.updatedAt)) === todayKey.value).length +
  schedule.items.reduce((count, item) => count + Object.values(item.exceptions || {}).filter(ex =>
    ex.status === 'done' && dayOf(new Date(ex.at)) === todayKey.value,
  ).length, 0),
)

const progressMap = computed(() => {
  const counts: Record<string, { done: number; total: number }> = {}
  for (const child of schedule.items) {
    if (!child.parentId) continue
    const bucket = counts[child.parentId] ||= { done: 0, total: 0 }
    bucket.total++
    if (child.done) bucket.done++
  }
  return counts
})

const tagSummaries = computed(() => {
  const counts = new Map<string, number>()
  for (const item of schedule.items) {
    if (item.done) continue
    for (const tag of item.tags || []) {
      counts.set(tag, (counts.get(tag) || 0) + 1)
    }
  }
  return Array.from(counts.entries())
    .map(([name, count]) => ({ name, count }))
    .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name))
})

const unscheduledItems = computed(() =>
  schedule.items
    .filter(item => !item.done && !item.schedule?.slot?.start && !item.schedule?.slot?.due)
    .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt)),
)

function buildRowsForView(viewId: string): AgendaRow[] {
  const result: AgendaRow[] = []
  const add = (item: AgendaItem, entry?: AgendaEntry) => result.push({ item, entry, key: item.id + '/' + (entry?.position ?? '') })
  if (viewId === 'today' || viewId === 'week') {
    const start = todayKey.value
    const end = dayOf(shiftDay(parseDayKey(start), viewId === 'week' ? 7 : 1))
    for (const entry of activeEntries.value) {
      if (covers(entry, start, end)) {
        const item = schedule.agenda.items[entry.itemId]
        if (item) add(item, entry)
      }
    }
    if (viewId === 'today') {
      for (const item of schedule.items) {
        if (item.done || result.some(row => row.item.id === item.id)) continue
        const latest = schedule.agenda.runs?.[item.id]?.[0]
        const nextToday = (item.actions || []).some(action => action.nextAt && dayOf(new Date(action.nextAt)) === todayKey.value)
        if (pendingIds.value.has(item.id) || overdueIds.value.has(item.id) || nextToday || (latest && dayOf(new Date(latest.startedAt)) === todayKey.value)) {
          add(item)
        }
      }
    }
    return result
  }
  for (const item of schedule.items) {
    if (viewId === 'done') {
      if (item.done) add(item)
      else {
        for (const [pos, ex] of Object.entries(item.exceptions || {})) {
          if (ex.status === 'done') add(item, { ...ex, position: Number(pos), itemId: item.id })
        }
      }
      continue
    }
    if (item.done && !(viewId === 'pending' && pendingIds.value.has(item.id))) continue
    const actionsLen = (item.actions || []).length
    if (viewId === 'inbox' && (item.schedule?.slot?.start || item.schedule?.slot?.due || actionsLen)) continue
    if (viewId === 'tracking' && !actionsLen && item.owner === 'me' && !progressMap.value[item.id]) continue
    if (viewId === 'pending' && !pendingIds.value.has(item.id)) continue
    add(item)
  }
  return result
}

const currentRows = computed<AgendaRow[]>(() => {
  if (selection.value.kind === 'tag') {
    const tag = selection.value.tag
    return schedule.items
      .filter(item => (item.tags || []).includes(tag))
      .map(item => ({ item, key: item.id + '/' }))
  }
  if (selection.value.id === 'calendar') return []
  return buildRowsForView(selection.value.id)
})

const sidebarCounts = computed<SidebarCounts>(() => ({
  today: buildRowsForView('today').length,
  week: buildRowsForView('week').length,
  inbox: buildRowsForView('inbox').length,
  tracking: buildRowsForView('tracking').length,
  pending: pendingCount.value,
  done: buildRowsForView('done').length,
  all: schedule.items.filter(item => !item.done).length,
}))

const viewTitles: Record<string, string> = {
  today: '今日',
  week: '最近七天',
  inbox: '收集箱',
  calendar: '日历',
  tracking: 'AI 跟进',
  pending: '待确认',
  done: '已完成',
  all: '全部事项',
}

const currentTitle = computed(() =>
  selection.value.kind === 'tag' ? `# ${selection.value.tag}` : tr(viewTitles[selection.value.id] || '日程'),
)

const isCalendarMode = computed(() => selection.value.kind === 'view' && selection.value.id === 'calendar')
const selectedKey = computed(() => selectedItemId.value ? selectedItemId.value + '/' + (selectedPosition.value ?? '') : '')
const selectedItem = computed(() => {
  const item = selectedItemId.value ? schedule.agenda.items?.[selectedItemId.value] : undefined
  return item && !item.deleted ? item : undefined
})
const selectedEntry = computed(() => {
  if (!selectedItem.value || selectedPosition.value === undefined) return undefined
  return schedule.entries.find(e => e.itemId === selectedItem.value!.id && e.position === selectedPosition.value)
})

const showInlineInspector = computed(() => !inspectorOverlayMode.value && !isCalendarMode.value)
const showOverlayInspector = computed(() => Boolean(selectedItem.value && detailSheetOpen.value && (inspectorOverlayMode.value || isCalendarMode.value)))

function selectSelection(next: ScheduleSelection) {
  selection.value = next
  searchQuery.value = ''
  if (inspectorOverlayMode.value || (next.kind === 'view' && next.id === 'calendar')) {
    detailSheetOpen.value = false
  }
}

function selectRow(row: AgendaRow) {
  if (selectedKey.value === row.key && !inspectorOverlayMode.value && !isCalendarMode.value) {
    selectedItemId.value = ''
    selectedPosition.value = undefined
    return
  }
  selectedItemId.value = row.item.id
  selectedPosition.value = row.entry?.position
  detailSheetOpen.value = true
}

function selectOccurrence(item: AgendaItem, entry?: AgendaEntry) {
  selectedItemId.value = item.id
  selectedPosition.value = entry?.position
  detailSheetOpen.value = true
}

function showItemById(id: string) {
  const item = schedule.agenda.items?.[id]
  if (!item || item.deleted) return
  if (selection.value.kind === 'view' && selection.value.id === 'calendar') {
    // Keep calendar open and show inspector overlay
  } else {
    selection.value = { kind: 'view', id: item.done ? 'done' : 'all' }
  }
  selectedItemId.value = id
  selectedPosition.value = undefined
  detailSheetOpen.value = true
}

function toggleSidebar() {
  if (isCompact.value) drawerOpen.value = !drawerOpen.value
  else sidebarCollapsed.value = !sidebarCollapsed.value
}

// CRUD handlers
async function handleCreateItem(item: AgendaItem) {
  try {
    const receipt = await schedule.command('save', item)
    if (receipt) {
      selectedItemId.value = receipt.itemId
      selectedPosition.value = undefined
      showToast(tr('已添加「{0}」', [item.title]))
    }
  } catch (cause) {
    schedule.error = extractErrorMessage(cause, tr('创建失败'))
  }
}

async function handleCalendarQuickCreate(payload: { title: string; dateKey: string; startTime?: string; endTime?: string }) {
  const slot = payload.startTime
    ? { start: `${payload.dateKey}T${payload.startTime}`, ...(payload.endTime ? { end: `${payload.dateKey}T${payload.endTime}` } : {}) }
    : { start: payload.dateKey }
  await handleCreateItem({
    id: '',
    version: 0,
    title: payload.title,
    description: '',
    priority: 0,
    tags: [],
    owner: 'me',
    source: { kind: 'agenda', ref: 'calendar' },
    schedule: { timezone: localZone, repeat: '', every: 1, slot },
    position: 0,
    actions: [],
    done: false,
    updatedAt: new Date().toISOString(),
  })
}

async function handleToggleComplete(item: AgendaItem, entry?: AgendaEntry) {
  try {
    if (item.done) {
      await schedule.command('reopen', item)
      showToast(tr('已重开「{0}」', [item.title]))
      return
    }
    if (entry && item.schedule.repeat) {
      await schedule.command('occurrence', item, { operation: 'done', position: entry.position })
      showToast(tr('已完成本次「{0}」', [item.title]))
      return
    }
    const receipt = await schedule.command('complete', item)
    if (receipt) {
      showToast(tr('已完成「{0}」', [item.title]), async () => {
        const latest = schedule.agenda.items?.[item.id]
        if (latest && latest.done) await schedule.command('reopen', latest)
      })
    }
  } catch (cause) {
    schedule.error = extractErrorMessage(cause, tr('操作失败'))
  }
}

async function handleQuickMoveDate(item: AgendaItem, dayKey: string) {
  const copy = JSON.parse(JSON.stringify(item)) as AgendaItem
  const prev = copy.schedule.slot
  const timePart = (prev.start || '').length > 10 ? prev.start!.slice(10) : ''
  const endPart = (prev.end || '').length > 10 ? prev.end!.slice(10) : ''
  copy.schedule.slot = {
    ...prev,
    start: dayKey + timePart,
    ...(prev.end ? { end: dayKey + endPart } : {}),
  }
  try {
    await schedule.command('save', copy)
    showToast(tr('已移至 {0}', [dayKey]))
  } catch (cause) {
    schedule.error = extractErrorMessage(cause, tr('改期失败'))
  }
}

async function handleReschedule(payload: { item: AgendaItem; entry?: AgendaEntry; dateKey: string; startTime?: string }) {
  const { item, entry, dateKey, startTime } = payload
  const baseSlot = entry?.slot || item.schedule.slot
  let nextSlot = { ...baseSlot }
  if (startTime) {
    const startWall = `${dateKey}T${startTime}`
    let endWall: string | undefined
    if (baseSlot.start && baseSlot.end && baseSlot.start.length > 10 && baseSlot.end.length > 10) {
      const diffMs = Date.parse(baseSlot.end) - Date.parse(baseSlot.start)
      if (diffMs > 0) {
        const endDate = new Date(Date.parse(startWall) + diffMs)
        const hh = String(endDate.getHours()).padStart(2, '0')
        const mm = String(endDate.getMinutes()).padStart(2, '0')
        endWall = `${dayOf(endDate)}T${hh}:${mm}`
      }
    }
    if (!endWall) {
      const nextHour = Math.min(23, Number(startTime.slice(0, 2)) + 1)
      endWall = `${dateKey}T${String(nextHour).padStart(2, '0')}:${startTime.slice(3, 5)}`
    }
    nextSlot = { ...baseSlot, start: startWall, end: endWall }
  } else {
    const timePart = (baseSlot.start || '').length > 10 ? baseSlot.start!.slice(10) : ''
    const endPart = (baseSlot.end || '').length > 10 ? baseSlot.end!.slice(10) : ''
    nextSlot = {
      ...baseSlot,
      start: dateKey + timePart,
      ...(baseSlot.end ? { end: dateKey + endPart } : {}),
    }
  }
  try {
    if (entry && item.schedule.repeat) {
      await schedule.command('occurrence', item, { position: entry.position, operation: 'move', slot: nextSlot })
    } else {
      const copy = JSON.parse(JSON.stringify(item)) as AgendaItem
      copy.schedule.slot = nextSlot
      await schedule.command('save', copy)
    }
    showToast(tr('已改期至 {0}{1}', [dateKey, startTime ? ' ' + startTime : '']))
  } catch (cause) {
    schedule.error = extractErrorMessage(cause, tr('改期失败'))
  }
}

async function handleQuickPriority(item: AgendaItem, priority: AgendaPriority) {
  const copy = JSON.parse(JSON.stringify(item)) as AgendaItem
  copy.priority = priority
  try {
    await schedule.command('save', copy)
  } catch (cause) {
    schedule.error = extractErrorMessage(cause, tr('更新失败'))
  }
}

async function handleDeleteItem(item: AgendaItem) {
  try {
    const receipt = await schedule.command('delete', item)
    if (receipt) {
      if (selectedItemId.value === item.id) {
        selectedItemId.value = ''
        selectedPosition.value = undefined
        detailSheetOpen.value = false
      }
      showToast(tr('已删除「{0}」', [item.title]))
    }
  } catch (cause) {
    schedule.error = extractErrorMessage(cause, tr('删除失败'))
  }
}

function handleItemDeleted(id: string) {
  if (selectedItemId.value === id) {
    selectedItemId.value = ''
    selectedPosition.value = undefined
    detailSheetOpen.value = false
  }
  showToast(tr('事项已删除'))
}

// AI Companion integration — keep ScheduleStage open side-by-side on desktop!
function openDialogueWithPrompt(promptText: string) {
  studio.insertQuote(promptText)
  if (!isMobile.value && viewportWidth.value > 960) {
    if (!stage.companionOpen) stage.toggleCompanion()
  } else {
    stage.closeSchedule()
  }
}

function triggerAiWorkflow(intent: AIScheduleIntent, targetItem?: AgendaItem) {
  const prompt = buildAISchedulePrompt(intent, {
    todayKey: todayKey.value,
    timezone: localZone,
    selectedItem: targetItem || selectedItem.value,
    inboxItems: buildRowsForView('inbox').map(r => r.item),
    todayItems: buildRowsForView('today').map(r => r.item),
    conflictCount: conflictsSet.value.size,
  })
  openDialogueWithPrompt(prompt)
}

function askAiFreeText(text: string) {
  const prompt = buildAISchedulePrompt('create_watch', {
    todayKey: todayKey.value,
    timezone: localZone,
    freeText: text,
  })
  openDialogueWithPrompt(prompt)
}

watch(() => stage.scheduleSeed, seed => {
  if (!seed) return
  if (seed.pending) {
    selection.value = { kind: 'view', id: 'pending' }
  } else if (seed.itemId) {
    showItemById(seed.itemId)
  } else {
    if (isCalendarMode.value || (selection.value.kind === 'view' && selection.value.id === 'done')) {
      selection.value = { kind: 'view', id: 'today' }
    }
    activeSeed.value = { ...seed }
  }
  stage.scheduleSeed = null
}, { immediate: true })

watch([todayKey, isCalendarMode, calCursor, () => schedule.agenda.seq], () => {
  let from: Date
  let until: Date
  if (isCalendarMode.value) {
    const c = parseDayKey(calCursor.value)
    const cells = monthGridDays(c.getFullYear(), c.getMonth())
    from = shiftDay(cells[0].date, -2)
    until = shiftDay(cells[cells.length - 1].date, 15)
  } else {
    from = shiftDay(now.value, -31)
    until = shiftDay(now.value, 16)
  }
  void schedule.loadWindow(from, until, !studio.wsConnected)
  if (typeof document === 'undefined' || !document.hidden) studio.markAgendaReviewed()
}, { immediate: true })

onMounted(() => {
  studio.markAgendaReviewed()
  handleResize()
  window.addEventListener('resize', handleResize)
  if (typeof ResizeObserver !== 'undefined' && stageEl.value) {
    resizeObserver = new ResizeObserver(entries => {
      const width = entries[0]?.contentRect.width
      if (width && width > 0) stageWidth.value = width
    })
    resizeObserver.observe(stageEl.value)
  }
})

const timer = setInterval(() => {
  now.value = new Date()
  if (typeof document !== 'undefined' && !document.hidden && (!studio.wsConnected || schedule.transfers.length)) {
    void schedule.refresh(true)
  }
}, 30000)

onUnmounted(() => {
  clearInterval(timer)
  clearTimeout(toastTimer)
  window.removeEventListener('resize', handleResize)
  resizeObserver?.disconnect()
})
</script>

<template>
  <section ref="stageEl" class="schedule-stage schedule-ui" :class="{ compact: isCompact, mobile: isMobile }">
    <div class="sch-workspace">
      <ScheduleSidebar
        v-if="sidebarVisibleInline"
        :selection="selection"
        :counts="sidebarCounts"
        :tags="tagSummaries"
        :can-enable-notif="canEnableNotif"
        @select="selectSelection"
        @enable-notif="enableDesktopNotif"
      />

      <CalendarPane
        v-if="isCalendarMode"
        v-model:cursor-date="calCursor"
        v-model:sub-view="calSubView"
        :today-key="todayKey"
        :now="now"
        :entries="schedule.entries"
        :items-map="schedule.agenda.items"
        :unscheduled-items="unscheduledItems"
        :conflict-entries="conflictsSet"
        :selected-key="selectedKey"
        :sidebar-expanded="isCompact ? drawerOpen : !sidebarCollapsed"
        :is-mobile="isMobile"
        :is-compact="isCompact"
        :busy="schedule.busy"
        @toggle-sidebar="toggleSidebar"
        @close-stage="stage.closeSchedule()"
        @select-occurrence="selectOccurrence"
        @toggle-complete="handleToggleComplete"
        @quick-create="handleCalendarQuickCreate"
        @reschedule="handleReschedule"
        @trigger-ai-schedule="triggerAiWorkflow('time_block')"
      />

      <TaskListPane
        v-else
        :title="currentTitle"
        :selection="selection"
        :rows="currentRows"
        :selected-key="selectedKey"
        :today-key="todayKey"
        :now="now"
        :sort-by="sortBy"
        :search-query="searchQuery"
        :sidebar-expanded="isCompact ? drawerOpen : !sidebarCollapsed"
        :busy="schedule.busy"
        :error="schedule.error"
        :overdue-ids="overdueIds"
        :conflict-entries="conflictsSet"
        :pending-ids="pendingIds"
        :progress-map="progressMap"
        :items-map="schedule.agenda.items"
        :runs-map="schedule.agenda.runs"
        :transfers="schedule.transfers"
        :completed-today="completedToday"
        :failed-today="failedToday"
        :pending-count="pendingCount"
        :seed="activeSeed"
        @toggle-sidebar="toggleSidebar"
        @close-stage="stage.closeSchedule()"
        @select-row="selectRow"
        @toggle-complete="row => handleToggleComplete(row.item, row.entry)"
        @create-item="handleCreateItem"
        @quick-move-date="handleQuickMoveDate"
        @quick-set-priority="handleQuickPriority"
        @delete-item="handleDeleteItem"
        @update-sort="sortBy = $event"
        @update-search="searchQuery = $event"
        @refresh="schedule.refresh(true)"
        @trigger-ai="triggerAiWorkflow"
        @ask-ai-text="askAiFreeText"
        @clear-seed="activeSeed = null"
      />

      <template v-if="showInlineInspector">
        <ItemInspector
          v-if="selectedItem"
          :item="selectedItem"
          :entry="selectedEntry"
          :today-key="todayKey"
          @select="showItemById"
          @deleted="handleItemDeleted"
          @toggle-complete="handleToggleComplete"
          @ai-breakdown="item => triggerAiWorkflow('breakdown', item)"
          @discuss="openDialogueWithPrompt"
          @toast="msg => showToast(msg)"
        />
        <aside v-else class="sch-inspector empty-placeholder" :aria-label="tr('事项详情')">
          <div class="sch-empty-inspector">
            <ListChecks :size="32" :stroke-width="1.35" />
            <p>{{ tr('点击任意日程查看详情、编辑时间与子任务，或配置 AI 自动化动作') }}</p>
          </div>
        </aside>
      </template>
    </div>

    <!-- Compact / Mobile Sidebar Drawer -->
    <div v-if="isCompact && drawerOpen" class="sch-drawer-backdrop" @click="drawerOpen = false">
      <div class="sch-drawer-left" @click.stop>
        <ScheduleSidebar
          in-drawer
          :selection="selection"
          :counts="sidebarCounts"
          :tags="tagSummaries"
          :can-enable-notif="canEnableNotif"
          @select="selectSelection"
          @close-drawer="drawerOpen = false"
          @enable-notif="enableDesktopNotif"
        />
      </div>
    </div>

    <!-- Compact / Mobile / Calendar Overlay Inspector -->
    <div
      v-if="showOverlayInspector && selectedItem"
      class="sch-drawer-backdrop right"
      :class="{ 'mobile-sheet': isMobile }"
      @click="!isMobile && (detailSheetOpen = false)"
    >
      <div class="sch-drawer-right" @click.stop>
        <ItemInspector
          :item="selectedItem"
          :entry="selectedEntry"
          :today-key="todayKey"
          :is-mobile="isMobile"
          show-close
          @select="showItemById"
          @close="detailSheetOpen = false"
          @deleted="handleItemDeleted"
          @toggle-complete="handleToggleComplete"
          @ai-breakdown="item => triggerAiWorkflow('breakdown', item)"
          @discuss="openDialogueWithPrompt"
          @toast="msg => showToast(msg)"
        />
      </div>
    </div>

    <!-- Floating Undo Toast -->
    <div v-if="toast" class="sch-toast" role="status">
      <span>{{ toast.message }}</span>
      <button v-if="toast.undo" type="button" class="sch-toast-undo" @click="runUndo">{{ tr('撤销') }}</button>
    </div>
  </section>
</template>
