<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  AlertTriangle,
  ArrowUpDown,
  Bot,
  CalendarClock,
  ChevronDown,
  ChevronRight,
  Flag,
  Inbox,
  ListChecks,
  MoreHorizontal,
  PanelLeftClose,
  PanelLeftOpen,
  Radar,
  Search,
  Sparkles,
  Trash2,
  X,
} from 'lucide-vue-next'
import { t as tr, useI18n } from '@/i18n'
import type { AgendaEntry, AgendaItem, AgendaRun } from '@/kernel/journal.generated'
import type { ScheduleSeed } from '@/stores/stageStore'
import PriorityCheck from './PriorityCheck.vue'
import QuickAddBar from './QuickAddBar.vue'
import {
  addDaysKey,
  entryDay,
  formatSlotLabel,
  normalizePriority,
  PRIORITY_META,
  type AgendaPriority,
  type AIScheduleIntent,
  type ScheduleSelection,
  type ScheduleSortBy,
} from './planning'

export interface AgendaRow {
  item: AgendaItem
  entry?: AgendaEntry
  key: string
}

interface RowGroup {
  id: string
  label: string
  rows: AgendaRow[]
  accent?: 'danger' | 'warn' | 'accent'
}

const props = defineProps<{
  title: string
  selection: ScheduleSelection
  rows: AgendaRow[]
  selectedKey: string
  todayKey: string
  now: Date
  sortBy: ScheduleSortBy
  searchQuery: string
  sidebarExpanded: boolean
  busy?: boolean
  error?: string
  overdueIds: Set<string>
  conflictEntries: Set<AgendaEntry>
  pendingIds: Set<string>
  progressMap: Record<string, { done: number; total: number }>
  itemsMap: Record<string, AgendaItem>
  runsMap: Record<string, AgendaRun[]>
  transfers: { id: string; name: string; phase: string; enabled: boolean }[]
  completedToday: number
  failedToday: number
  pendingCount: number
  seed?: ScheduleSeed | null
}>()

const emit = defineEmits<{
  toggleSidebar: []
  closeStage: []
  selectRow: [row: AgendaRow]
  toggleComplete: [row: AgendaRow]
  createItem: [item: AgendaItem]
  quickMoveDate: [item: AgendaItem, dayKey: string]
  quickSetPriority: [item: AgendaItem, priority: AgendaPriority]
  deleteItem: [item: AgendaItem]
  updateSort: [sort: ScheduleSortBy]
  updateSearch: [query: string]
  refresh: []
  triggerAi: [intent: AIScheduleIntent, item?: AgendaItem]
  askAiText: [text: string]
  clearSeed: []
}>()

const { locale } = useI18n()
const collapsed = ref<Record<string, boolean>>({ completed: true })
const sortOpen = ref(false)
const aiMenuOpen = ref(false)
const searchOpen = ref(false)
const rowMenu = ref<{ x: number; y: number; row: AgendaRow } | null>(null)
const quickAddRef = ref<InstanceType<typeof QuickAddBar> | null>(null)

const phases: Record<string, string> = {
  frozen: '迁移暂停，系统会自动重试',
  returning: '正在交还原调度器',
  waiting: '等待迁移',
  legacy: '原调度器管理',
}
const owners: Record<string, string> = { me: '我', shared: '共同完成', assistant: '小明' }

const isDoneView = computed(() => props.selection.kind === 'view' && props.selection.id === 'done')
const isTodayView = computed(() => props.selection.kind === 'view' && props.selection.id === 'today')
const isWeekView = computed(() => props.selection.kind === 'view' && props.selection.id === 'week')
const isInboxView = computed(() => props.selection.kind === 'view' && props.selection.id === 'inbox')
const defaultAddDate = computed(() => (isTodayView.value ? props.todayKey : ''))
const defaultAddTag = computed(() => (props.selection.kind === 'tag' ? props.selection.tag : ''))

const primaryAiIntent = computed<AIScheduleIntent>(() => {
  if (isInboxView.value) return 'organize_inbox'
  if (isTodayView.value || isWeekView.value) return 'time_block'
  return 'create_watch'
})

const primaryAiLabel = computed(() => {
  if (primaryAiIntent.value === 'organize_inbox') return tr('AI 整理收集箱')
  if (primaryAiIntent.value === 'time_block') return tr('AI 智能排期')
  return tr('AI 托管日程')
})

const filteredRows = computed(() => {
  const q = props.searchQuery.trim().toLowerCase()
  if (!q) return props.rows
  return props.rows.filter(({ item }) =>
    item.title.toLowerCase().includes(q) ||
    (item.description || '').toLowerCase().includes(q) ||
    (item.tags || []).some(tag => tag.toLowerCase().includes(q)),
  )
})

function sortRows(list: AgendaRow[]) {
  const copy = [...list]
  copy.sort((a, b) => {
    if (props.sortBy === 'priority') {
      const diff = normalizePriority(b.item.priority) - normalizePriority(a.item.priority)
      if (diff !== 0) return diff
    } else if (props.sortBy === 'due') {
      const da = a.item.schedule?.slot?.due || a.entry?.at || '~'
      const db = b.item.schedule?.slot?.due || b.entry?.at || '~'
      const diff = da.localeCompare(db)
      if (diff !== 0) return diff
    } else if (props.sortBy === 'updated') {
      return b.item.updatedAt.localeCompare(a.item.updatedAt)
    }
    if (a.entry || b.entry) {
      const diff = (a.entry?.at || '~').localeCompare(b.entry?.at || '~')
      if (diff !== 0) return diff
    }
    const prio = normalizePriority(b.item.priority) - normalizePriority(a.item.priority)
    if (prio !== 0) return prio
    return b.item.updatedAt.localeCompare(a.item.updatedAt)
  })
  return copy
}

const groups = computed<RowGroup[]>(() => {
  if (isDoneView.value) {
    return filteredRows.value.length ? [{ id: 'done-list', label: tr('已完成'), rows: sortRows(filteredRows.value) }] : []
  }

  const active = filteredRows.value.filter(r => !r.item.done && r.entry?.status !== 'done')
  const completed = filteredRows.value.filter(r => r.item.done || r.entry?.status === 'done')
  const res: RowGroup[] = []

  const pendingList = active.filter(r => props.pendingIds.has(r.item.id))
  const rest = active.filter(r => !props.pendingIds.has(r.item.id))
  if (pendingList.length && !(props.selection.kind === 'view' && props.selection.id === 'pending')) {
    res.push({ id: 'pending', label: tr('待确认与审批'), rows: sortRows(pendingList), accent: 'warn' })
  }

  if (isTodayView.value) {
    const overdueList = rest.filter(r => props.overdueIds.has(r.item.id))
    const todayList = rest.filter(r => !props.overdueIds.has(r.item.id))
    if (overdueList.length) res.push({ id: 'overdue', label: tr('已逾期'), rows: sortRows(overdueList), accent: 'danger' })
    if (todayList.length || !res.length) res.push({ id: 'today', label: tr('今日安排'), rows: sortRows(todayList) })
  } else if (isWeekView.value) {
    const tomorrow = addDaysKey(props.todayKey, 1)
    const overdueList = rest.filter(r => props.overdueIds.has(r.item.id))
    const todayList: AgendaRow[] = []
    const tomorrowList: AgendaRow[] = []
    const laterList: AgendaRow[] = []
    for (const r of rest) {
      if (props.overdueIds.has(r.item.id)) continue
      const day = r.entry ? entryDay(r.entry) : (r.item.schedule?.slot?.start || r.item.schedule?.slot?.due || '').slice(0, 10)
      if (!day || day <= props.todayKey) todayList.push(r)
      else if (day === tomorrow) tomorrowList.push(r)
      else laterList.push(r)
    }
    if (overdueList.length) res.push({ id: 'overdue', label: tr('已逾期'), rows: sortRows(overdueList), accent: 'danger' })
    if (todayList.length) res.push({ id: 'today', label: tr('今天'), rows: sortRows(todayList), accent: 'accent' })
    if (tomorrowList.length) res.push({ id: 'tomorrow', label: tr('明天'), rows: sortRows(tomorrowList) })
    if (laterList.length) res.push({ id: 'later', label: tr('未来几天'), rows: sortRows(laterList) })
  } else {
    const target = props.selection.kind === 'view' && props.selection.id === 'pending' ? active : rest
    if (target.length) res.push({ id: 'active', label: tr('进行中'), rows: sortRows(target) })
  }

  if (completed.length) {
    res.push({ id: 'completed', label: tr('已完成'), rows: sortRows(completed) })
  }
  return res.filter(g => g.rows.length > 0)
})

const activeCount = computed(() => filteredRows.value.filter(r => !r.item.done && r.entry?.status !== 'done').length)

function displayRowTime(row: AgendaRow) {
  if (row.entry) {
    if (row.entry.status === 'done') return new Date(row.entry.at).toLocaleDateString(locale.value)
    return formatSlotLabel(row.entry.slot, props.todayKey, locale.value)
  }
  const slot = row.item.schedule?.slot
  if (!slot?.start && !slot?.due) return ''
  return formatSlotLabel(slot, props.todayKey, locale.value)
}

function rowAiStatus(item: AgendaItem) {
  const actions = item.actions || []
  const runs = props.runsMap[item.id] || []
  const latest = runs[0]
  if (props.pendingIds.has(item.id)) return { kind: 'warn', text: tr('待确认') }
  if (latest?.status === 'running') return { kind: 'running', text: tr('运行中') }
  if (latest?.status === 'failed') return { kind: 'danger', text: tr('执行失败') }
  const watchAct = actions.find(a => a.watch && a.enabled)
  if (watchAct) {
    if (watchAct.lastSuccess) {
      const mins = Math.max(0, Math.floor((props.now.getTime() - Date.parse(watchAct.lastSuccess)) / 60000))
      return { kind: 'ai', text: mins < 60 ? tr('持续关注 · {0}分前', [mins]) : tr('持续关注') }
    }
    return { kind: 'ai', text: tr('持续关注') }
  }
  const autoAct = actions.find(a => a.executorKind !== 'reminder' && a.enabled)
  if (autoAct) return { kind: 'ai', text: tr('AI 动作') }
  return null
}

function openRowMenu(event: MouseEvent, row: AgendaRow) {
  event.stopPropagation()
  const target = event.currentTarget as HTMLElement | null
  const rect = target?.getBoundingClientRect()
  const rawX = rect ? rect.left - 140 : event.clientX
  const rawY = rect ? rect.bottom + 4 : event.clientY
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  const vh = typeof window !== 'undefined' ? window.innerHeight : 768
  const x = Math.max(8, Math.min(rawX, vw - 208))
  const y = Math.max(8, Math.min(rawY, vh - 310))
  rowMenu.value = { x, y, row }
  sortOpen.value = false
  aiMenuOpen.value = false
}

function closeMenus() {
  rowMenu.value = null
  sortOpen.value = false
  aiMenuOpen.value = false
}

function toggleGroup(id: string) {
  collapsed.value = { ...collapsed.value, [id]: !collapsed.value[id] }
}

const sortOptions: { id: ScheduleSortBy; label: string }[] = [
  { id: 'default', label: '智能时间排序' },
  { id: 'priority', label: '按优先级' },
  { id: 'due', label: '按截止时间' },
  { id: 'updated', label: '按最近更新' },
]

defineExpose({ focusQuickAdd: () => quickAddRef.value?.focus() })
</script>

<template>
  <section class="sch-list-pane" @click="closeMenus">
    <header class="sch-pane-header">
      <div class="sch-pane-head-left">
        <button
          type="button"
          class="sch-icon-btn"
          :aria-label="sidebarExpanded ? tr('收起视图栏') : tr('展开视图栏')"
          :title="sidebarExpanded ? tr('收起视图栏') : tr('展开视图栏')"
          @click="emit('toggleSidebar')"
        >
          <PanelLeftClose v-if="sidebarExpanded" :size="16" />
          <PanelLeftOpen v-else :size="16" />
        </button>
        <h2 class="sch-pane-title">{{ title }}</h2>
        <span class="sch-pane-count">{{ activeCount }}</span>
      </div>

      <div class="sch-pane-head-right" @click.stop>
        <div class="sch-ai-split">
          <button
            type="button"
            class="sch-ai-pill"
            @click="emit('triggerAi', primaryAiIntent)"
          >
            <Sparkles :size="13" />
            <span>{{ primaryAiLabel }}</span>
          </button>
          <button
            type="button"
            class="sch-ai-caret"
            :aria-expanded="aiMenuOpen"
            :aria-label="tr('更多 AI 日程能力')"
            @click="aiMenuOpen = !aiMenuOpen; sortOpen = false; rowMenu = null"
          >
            <ChevronDown :size="13" />
          </button>

          <div v-if="aiMenuOpen" class="sch-popover sch-popover-ai">
            <button type="button" class="sch-pop-item" @click="aiMenuOpen = false; emit('triggerAi', 'time_block')">
              <CalendarClock :size="14" />
              <div class="sch-pop-copy">
                <strong>{{ tr('今日智能排期') }}</strong>
                <small>{{ tr('按空档与冲突编排时间块') }}</small>
              </div>
            </button>
            <button type="button" class="sch-pop-item" @click="aiMenuOpen = false; emit('triggerAi', 'organize_inbox')">
              <Inbox :size="14" />
              <div class="sch-pop-copy">
                <strong>{{ tr('一键整理收集箱') }}</strong>
                <small>{{ tr('自动补全优先级、标签与日期') }}</small>
              </div>
            </button>
            <button type="button" class="sch-pop-item" @click="aiMenuOpen = false; emit('triggerAi', 'create_watch')">
              <Radar :size="14" />
              <div class="sch-pop-copy">
                <strong>{{ tr('创建 AI 持续关注') }}</strong>
                <small>{{ tr('定时检查信息变动并提醒') }}</small>
              </div>
            </button>
          </div>
        </div>

        <button
          type="button"
          class="sch-icon-btn"
          :class="{ active: searchOpen || Boolean(searchQuery) }"
          :title="tr('筛选事项')"
          :aria-label="tr('筛选事项')"
          @click="searchOpen = !searchOpen"
        >
          <Search :size="15" />
        </button>

        <div class="sch-rel">
          <button
            type="button"
            class="sch-icon-btn"
            :class="{ active: sortBy !== 'default' }"
            :title="tr('排序方式')"
            :aria-label="tr('排序方式')"
            @click="sortOpen = !sortOpen; aiMenuOpen = false; rowMenu = null"
          >
            <ArrowUpDown :size="15" />
          </button>
          <div v-if="sortOpen" class="sch-popover sch-popover-sort">
            <button
              v-for="opt in sortOptions"
              :key="opt.id"
              type="button"
              class="sch-pop-item"
              :class="{ active: sortBy === opt.id }"
              @click="emit('updateSort', opt.id); sortOpen = false"
            >
              <span>{{ tr(opt.label) }}</span>
              <span v-if="sortBy === opt.id" class="sch-check-mark">✓</span>
            </button>
          </div>
        </div>

        <button type="button" class="sch-icon-btn" :aria-label="tr('关闭日程')" :title="tr('关闭日程')" @click="emit('closeStage')">
          <X :size="16" />
        </button>
      </div>
    </header>

    <div v-if="searchOpen || searchQuery" class="sch-search-strip">
      <Search :size="13" />
      <input
        :value="searchQuery"
        :placeholder="tr('按标题、说明或标签筛选...')"
        @input="emit('updateSearch', ($event.target as HTMLInputElement).value)"
      />
      <button v-if="searchQuery" type="button" class="sch-icon-btn sm" @click="emit('updateSearch', '')">
        <X :size="13" />
      </button>
    </div>

    <div v-if="isTodayView" class="sch-summary-strip">
      <span class="sch-summary-date">{{ now.toLocaleDateString(locale, { month: 'long', day: 'numeric', weekday: 'short' }) }}</span>
      <span class="sch-stat-pill">{{ tr('今日完成 {0}', [completedToday]) }}</span>
      <span v-if="overdueIds.size" class="sch-stat-pill danger">{{ tr('已逾期 {0}', [overdueIds.size]) }}</span>
      <span v-if="conflictEntries.size" class="sch-stat-pill warn">{{ tr('时间冲突') }}</span>
      <span v-if="failedToday" class="sch-stat-pill danger">{{ tr('失败 {0}', [failedToday]) }}</span>
      <span v-if="pendingCount" class="sch-stat-pill warn">{{ tr('待确认 {0}', [pendingCount]) }}</span>
    </div>

    <div v-if="error" class="sch-error-bar" role="alert">
      <AlertTriangle :size="14" />
      <span>{{ error }}</span>
      <button type="button" class="sch-ghost-btn" @click="emit('refresh')">{{ tr('刷新') }}</button>
    </div>

    <QuickAddBar
      v-if="!isDoneView"
      ref="quickAddRef"
      :today-key="todayKey"
      :default-date="defaultAddDate"
      :default-tag="defaultAddTag"
      :busy="busy"
      :seed="seed"
      @create="emit('createItem', $event)"
      @ask-ai="emit('askAiText', $event)"
      @clear-seed="emit('clearSeed')"
    />

    <div class="sch-list-scroll">
      <section v-if="transfers.length && selection.kind === 'view' && ['tracking', 'all'].includes(selection.id)" class="sch-transfer-card">
        <h4>{{ tr('原有定时任务迁移中') }}</h4>
        <p v-for="transfer in transfers" :key="transfer.id">
          {{ transfer.name }} · {{ tr(phases[transfer.phase] || transfer.phase) }} · {{ transfer.enabled ? tr('启用') : tr('已停用') }}
        </p>
      </section>

      <div v-if="!groups.length && !error" class="sch-empty-state">
        <div class="sch-empty-title">{{ isTodayView ? tr('今天没有待办安排') : tr('暂无事项') }}</div>
        <p>{{ tr('在上方直接输入自然语言创建日程，或点击右上角交给小明智能排期。') }}</p>
      </div>

      <div v-for="group in groups" :key="group.id" class="sch-group">
        <button
          type="button"
          class="sch-group-head"
          :class="group.accent"
          @click="toggleGroup(group.id)"
        >
          <ChevronRight v-if="collapsed[group.id]" :size="14" />
          <ChevronDown v-else :size="14" />
          <span>{{ group.label }}</span>
          <span class="sch-group-count">{{ group.rows.length }}</span>
        </button>

        <div v-if="!collapsed[group.id]" class="sch-group-rows">
          <article
            v-for="row in group.rows"
            :key="row.key"
            class="sch-row"
            :class="{
              selected: selectedKey === row.key,
              completed: row.item.done || row.entry?.status === 'done',
              overdue: overdueIds.has(row.item.id),
            }"
            :data-item-id="row.item.id"
            @click="emit('selectRow', row)"
            @contextmenu.prevent="openRowMenu($event, row)"
          >
            <PriorityCheck
              :priority="row.item.priority"
              :completed="row.item.done || row.entry?.status === 'done'"
              :disabled="busy"
              @toggle="emit('toggleComplete', row)"
            />

            <div class="sch-row-body">
              <div class="sch-row-top">
                <button
                  type="button"
                  class="sch-row-title-btn open-item"
                  :aria-expanded="selectedKey === row.key"
                  @click.stop="emit('selectRow', row)"
                >
                  <span class="sch-row-title">{{ row.item.title }}</span>
                </button>
                <span v-if="progressMap[row.item.id]" class="sch-sub-pill">
                  <ListChecks :size="11" />
                  {{ progressMap[row.item.id].done }}/{{ progressMap[row.item.id].total }}
                </span>
              </div>

              <div class="sch-row-meta">
                <span v-if="displayRowTime(row)" class="sch-time-chip" :class="{ overdue: overdueIds.has(row.item.id) }">
                  {{ displayRowTime(row) }}
                </span>
                <span v-if="row.entry && conflictEntries.has(row.entry)" class="sch-badge danger">{{ tr('冲突') }}</span>
                <span v-if="rowAiStatus(row.item)" class="sch-badge" :class="rowAiStatus(row.item)!.kind">
                  <Bot :size="11" />
                  {{ rowAiStatus(row.item)!.text }}
                </span>
                <span v-if="row.item.owner !== 'me'" class="sch-badge subtle">{{ tr(owners[row.item.owner] || row.item.owner) }}</span>
                <span v-for="tag in (row.item.tags || []).slice(0, 2)" :key="tag" class="sch-tag-mini">#{{ tag }}</span>
                <span v-if="row.item.parentId && itemsMap[row.item.parentId]" class="sch-parent-hint">
                  ↳ {{ itemsMap[row.item.parentId].title }}
                </span>
              </div>

              <p v-if="runsMap[row.item.id]?.length && selectedKey !== row.key" class="sch-row-latest">
                {{ runsMap[row.item.id][0].error || runsMap[row.item.id][0].summary || tr('运行中') }}
              </p>
            </div>

            <button
              type="button"
              class="sch-row-more"
              :aria-label="tr('更多操作')"
              :title="tr('更多操作')"
              @click="openRowMenu($event, row)"
            >
              <MoreHorizontal :size="15" />
            </button>
          </article>
        </div>
      </div>
    </div>

    <div
      v-if="rowMenu"
      class="sch-popover sch-context-menu"
      :style="{ left: `${rowMenu.x}px`, top: `${rowMenu.y}px` }"
      @click.stop
    >
      <button type="button" class="sch-pop-item" @click="emit('quickMoveDate', rowMenu.row.item, todayKey); rowMenu = null">
        <span>{{ tr('移至今天') }}</span>
      </button>
      <button type="button" class="sch-pop-item" @click="emit('quickMoveDate', rowMenu.row.item, addDaysKey(todayKey, 1)); rowMenu = null">
        <span>{{ tr('移至明天') }}</span>
      </button>
      <button type="button" class="sch-pop-item" @click="emit('quickMoveDate', rowMenu.row.item, addDaysKey(todayKey, 7)); rowMenu = null">
        <span>{{ tr('移至下周') }}</span>
      </button>
      <div class="sch-pop-sep" />
      <button type="button" class="sch-pop-item ai" @click="emit('triggerAi', 'breakdown', rowMenu.row.item); rowMenu = null">
        <Sparkles :size="13" />
        <span>{{ tr('交给小明拆解子任务') }}</span>
      </button>
      <div class="sch-pop-sep" />
      <div class="sch-pop-prio-row">
        <button
          v-for="p in ([3, 2, 1, 0] as AgendaPriority[])"
          :key="p"
          type="button"
          class="sch-prio-dot-btn"
          :class="{ active: normalizePriority(rowMenu.row.item.priority) === p }"
          :title="tr(PRIORITY_META[p].label)"
          @click="emit('quickSetPriority', rowMenu.row.item, p); rowMenu = null"
        >
          <Flag :size="13" :style="{ color: PRIORITY_META[p].colorVar }" />
        </button>
      </div>
      <div class="sch-pop-sep" />
      <button type="button" class="sch-pop-item danger" @click="emit('deleteItem', rowMenu.row.item); rowMenu = null">
        <Trash2 :size="13" />
        <span>{{ tr('删除事项') }}</span>
      </button>
    </div>
  </section>
</template>
