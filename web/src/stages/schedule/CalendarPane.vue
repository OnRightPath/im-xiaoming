<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  Bot,
  CalendarPlus,
  ChevronLeft,
  ChevronRight,
  PanelLeftClose,
  PanelLeftOpen,
  PanelRightClose,
  PanelRightOpen,
  Plus,
  Sparkles,
  X,
} from 'lucide-vue-next'
import { t as tr, useI18n } from '@/i18n'
import type { AgendaEntry, AgendaItem } from '@/kernel/journal.generated'
import PriorityCheck from './PriorityCheck.vue'
import {
  addDaysKey,
  dayOf,
  entryDay,
  formatHumanDate,
  formatWallTime,
  monthGridDays,
  normalizePriority,
  parseDayKey,
  weekDaysOf,
  weekdayShort,
  type CalendarSubView,
} from './planning'

interface CalOccurrence {
  key: string
  item: AgendaItem
  entry: AgendaEntry
  dayKey: string
  startTime: string
  endTime: string
  allDay: boolean
  conflict: boolean
}

const props = defineProps<{
  cursorDate: string
  subView: CalendarSubView
  todayKey: string
  now: Date
  entries: AgendaEntry[]
  itemsMap: Record<string, AgendaItem>
  unscheduledItems: AgendaItem[]
  conflictEntries: Set<AgendaEntry>
  selectedKey: string
  sidebarExpanded: boolean
  isMobile?: boolean
  isCompact?: boolean
  busy?: boolean
}>()

const emit = defineEmits<{
  'update:cursorDate': [dayKey: string]
  'update:subView': [view: CalendarSubView]
  toggleSidebar: []
  closeStage: []
  selectOccurrence: [item: AgendaItem, entry?: AgendaEntry]
  toggleComplete: [item: AgendaItem, entry?: AgendaEntry]
  quickCreate: [payload: { title: string; dateKey: string; startTime?: string; endTime?: string }]
  reschedule: [payload: { item: AgendaItem; entry?: AgendaEntry; dateKey: string; startTime?: string }]
  triggerAiSchedule: []
}>()

const { locale } = useI18n()
const HOURS = Array.from({ length: 17 }, (_, i) => i + 7) // 07:00 - 23:00
const HOUR_HEIGHT = 52

const unscheduledOpen = ref(!props.isCompact)
const dragPayload = ref<{ itemId: string; entry?: AgendaEntry } | null>(null)
const dragOverTarget = ref('')
const quickCreateCell = ref<{ dateKey: string; startTime?: string } | null>(null)
const quickCreateTitle = ref('')
const mobileDayTitle = ref('')

const cursor = computed(() => parseDayKey(props.cursorDate))
const monthCells = computed(() => monthGridDays(cursor.value.getFullYear(), cursor.value.getMonth()))
const weekDays = computed(() => weekDaysOf(props.cursorDate))
const agendaDays = computed(() => Array.from({ length: 14 }, (_, i) => addDaysKey(props.cursorDate, i)))

const occurrencesByDate = computed(() => {
  const map: Record<string, CalOccurrence[]> = {}
  for (const entry of props.entries) {
    const item = props.itemsMap[entry.itemId]
    if (!item || item.deleted || entry.status === 'skip') continue
    const dayKey = entryDay(entry)
    const wall = entry.slot.start || entry.slot.due || ''
    const startTime = formatWallTime(entry.slot.start || entry.slot.due)
    const endTime = formatWallTime(entry.slot.end)
    const occ: CalOccurrence = {
      key: item.id + '/' + entry.position,
      item,
      entry,
      dayKey,
      startTime,
      endTime,
      allDay: wall.length === 10 || !startTime,
      conflict: props.conflictEntries.has(entry),
    }
    ;(map[dayKey] ||= []).push(occ)
  }
  for (const list of Object.values(map)) {
    list.sort((a, b) => {
      const doneDiff = Number(a.item.done || a.entry.status === 'done') - Number(b.item.done || b.entry.status === 'done')
      if (doneDiff !== 0) return doneDiff
      if (a.allDay !== b.allDay) return a.allDay ? -1 : 1
      return (a.startTime || '99:99').localeCompare(b.startTime || '99:99') ||
        normalizePriority(b.item.priority) - normalizePriority(a.item.priority)
    })
  }
  return map
})

const headerTitle = computed(() => {
  const d = cursor.value
  if (props.subView === 'month') {
    return d.toLocaleDateString(locale.value, { year: 'numeric', month: 'long' })
  }
  if (props.subView === 'week') {
    const first = parseDayKey(weekDays.value[0])
    const last = parseDayKey(weekDays.value[6])
    return `${first.toLocaleDateString(locale.value, { month: 'short', day: 'numeric' })} - ${last.toLocaleDateString(locale.value, { month: 'short', day: 'numeric' })}`
  }
  return `${d.toLocaleDateString(locale.value, { year: 'numeric', month: 'long', day: 'numeric' })} ${weekdayShort(props.cursorDate, locale.value)}`
})

const nowFloat = computed(() => props.now.getHours() + props.now.getMinutes() / 60)
const nowLineTop = computed(() => Math.max(0, (nowFloat.value - 7) * HOUR_HEIGHT))
const selectedDayOccurrences = computed(() => occurrencesByDate.value[props.cursorDate] || [])

function navigate(dir: -1 | 1) {
  if (props.subView === 'month') {
    const d = cursor.value
    emit('update:cursorDate', dayOf(new Date(d.getFullYear(), d.getMonth() + dir, 1)))
  } else if (props.subView === 'week') {
    emit('update:cursorDate', addDaysKey(props.cursorDate, dir * 7))
  } else {
    emit('update:cursorDate', addDaysKey(props.cursorDate, dir))
  }
}

function startDrag(itemId: string, entry?: AgendaEntry) {
  dragPayload.value = { itemId, entry }
}

function clearDragOver(target: string) {
  if (dragOverTarget.value === target) dragOverTarget.value = ''
}

function dropOn(dateKey: string, startTime?: string) {
  const drag = dragPayload.value
  dragPayload.value = null
  dragOverTarget.value = ''
  if (!drag) return
  const item = props.itemsMap[drag.itemId]
  if (!item) return
  emit('reschedule', { item, entry: drag.entry, dateKey, startTime })
}

function openCellCreate(dateKey: string, startTime?: string) {
  quickCreateCell.value = { dateKey, startTime }
  quickCreateTitle.value = ''
}

function commitCellCreate() {
  if (quickCreateCell.value && quickCreateTitle.value.trim()) {
    const { dateKey, startTime } = quickCreateCell.value
    let endTime: string | undefined
    if (startTime) {
      const hour = Number(startTime.slice(0, 2))
      if (hour < 23) endTime = `${String(hour + 1).padStart(2, '0')}:00`
    }
    emit('quickCreate', { title: quickCreateTitle.value.trim(), dateKey, startTime, endTime })
  }
  quickCreateCell.value = null
  quickCreateTitle.value = ''
}

function submitMobileDay() {
  const title = mobileDayTitle.value.trim()
  if (!title) return
  emit('quickCreate', { title, dateKey: props.cursorDate })
  mobileDayTitle.value = ''
}

function pillTone(item: AgendaItem) {
  const prio = normalizePriority(item.priority)
  if (prio === 3) return 'tone-danger'
  if (prio === 2) return 'tone-warn'
  if ((item.actions || []).some(a => a.executorKind !== 'reminder' && a.enabled)) return 'tone-ai'
  return 'tone-accent'
}

function blockSpan(occ: CalOccurrence) {
  const [sh, sm] = (occ.startTime || '09:00').split(':').map(Number)
  const start = sh + sm / 60
  let end = start + 1
  if (occ.endTime) {
    const [eh, em] = occ.endTime.split(':').map(Number)
    end = Math.max(start + 0.4, eh + em / 60)
  }
  return { start, end }
}

function blockGeometry(occ: CalOccurrence, list: CalOccurrence[], idx: number) {
  const { start, end } = blockSpan(occ)
  const top = Math.max(0, (start - 7) * HOUR_HEIGHT)
  const height = Math.max(24, (end - start) * HOUR_HEIGHT - 3)
  const overlapsPrev = idx > 0 && start < blockSpan(list[idx - 1]).end - 0.01
  const overlapsNext = idx + 1 < list.length && blockSpan(list[idx + 1]).start < end - 0.01
  if (overlapsPrev) {
    return {
      top: `${top}px`,
      height: `${height}px`,
      left: 'calc(50% + 1px)',
      width: 'calc(50% - 4px)',
      zIndex: 3,
    }
  }
  if (overlapsNext) {
    return {
      top: `${top}px`,
      height: `${height}px`,
      left: '3px',
      width: 'calc(50% - 4px)',
      zIndex: 2,
    }
  }
  return {
    top: `${top}px`,
    height: `${height}px`,
    left: '3px',
    right: '3px',
    zIndex: 2,
  }
}

const subViews: { id: CalendarSubView; label: string }[] = [
  { id: 'month', label: '月' },
  { id: 'week', label: '周' },
  { id: 'day', label: '日' },
  { id: 'agenda', label: '日程' },
]
</script>

<template>
  <section class="sch-cal-pane">
    <header class="sch-pane-header sch-cal-header">
      <div class="sch-pane-head-left">
        <button type="button" class="sch-icon-btn" :aria-label="tr('切换视图栏')" @click="emit('toggleSidebar')">
          <PanelLeftClose v-if="sidebarExpanded" :size="16" />
          <PanelLeftOpen v-else :size="16" />
        </button>
        <h2 class="sch-pane-title">{{ headerTitle }}</h2>
        <div class="sch-cal-nav">
          <button type="button" class="sch-ghost-btn sm" @click="emit('update:cursorDate', todayKey)">{{ tr('今天') }}</button>
          <button type="button" class="sch-icon-btn sm" :aria-label="tr('上一周期')" @click="navigate(-1)">
            <ChevronLeft :size="15" />
          </button>
          <button type="button" class="sch-icon-btn sm" :aria-label="tr('下一周期')" @click="navigate(1)">
            <ChevronRight :size="15" />
          </button>
        </div>
      </div>

      <div class="sch-pane-head-right">
        <button type="button" class="sch-ai-pill single" @click="emit('triggerAiSchedule')">
          <Sparkles :size="13" />
          <span>{{ isMobile ? tr('AI 排期') : tr('AI 时间块排期') }}</span>
        </button>

        <div class="sch-seg-cal" role="tablist" :aria-label="tr('日历视图')">
          <button
            v-for="v in subViews"
            :key="v.id"
            type="button"
            role="tab"
            :aria-selected="subView === v.id"
            :class="{ active: subView === v.id }"
            @click="emit('update:subView', v.id)"
          >
            {{ tr(v.label) }}
          </button>
        </div>

        <button
          type="button"
          class="sch-icon-btn"
          :class="{ active: unscheduledOpen }"
          :title="tr('未排期事项')"
          @click="unscheduledOpen = !unscheduledOpen"
        >
          <PanelRightClose v-if="unscheduledOpen" :size="16" />
          <PanelRightOpen v-else :size="16" />
        </button>

        <button type="button" class="sch-icon-btn" :aria-label="tr('关闭日程')" @click="emit('closeStage')">
          <X :size="16" />
        </button>
      </div>
    </header>

    <div class="sch-cal-body">
      <div class="sch-cal-main">
        <!-- Month View -->
        <div v-if="subView === 'month'" class="sch-month-stage">
          <div class="sch-month-grid-wrap" :class="{ compact: isMobile }">
            <div class="sch-weekdays">
              <span v-for="wd in ['一', '二', '三', '四', '五', '六', '日']" :key="wd">{{ isMobile ? wd : `周${wd}` }}</span>
            </div>

            <div class="sch-month-grid">
              <div
                v-for="cell in monthCells"
                :key="cell.dateKey"
                :data-date-cell="cell.dateKey"
                class="sch-month-cell"
                :class="{
                  dim: !cell.inCurrentMonth,
                  selected: cursorDate === cell.dateKey,
                  today: cell.dateKey === todayKey,
                  'drag-over': dragOverTarget === cell.dateKey,
                }"
                @click="emit('update:cursorDate', cell.dateKey)"
                @dblclick="!isMobile && openCellCreate(cell.dateKey)"
                @dragover.prevent="dragOverTarget = cell.dateKey"
                @dragleave="clearDragOver(cell.dateKey)"
                @drop="dropOn(cell.dateKey)"
              >
                <div class="sch-cell-top">
                  <span class="sch-cell-num" :class="{ today: cell.dateKey === todayKey }">{{ cell.day }}</span>
                  <button
                    v-if="!isMobile"
                    type="button"
                    class="sch-cell-add"
                    :title="tr('在此日新建')"
                    @click.stop="openCellCreate(cell.dateKey)"
                  >
                    <Plus :size="12" />
                  </button>
                </div>

                <form
                  v-if="!isMobile && quickCreateCell?.dateKey === cell.dateKey && !quickCreateCell.startTime"
                  class="sch-cell-form"
                  @submit.prevent="commitCellCreate"
                  @click.stop
                >
                  <input
                    v-model="quickCreateTitle"
                    autofocus
                    :placeholder="tr('回车创建...')"
                    @blur="commitCellCreate"
                    @keydown.esc="quickCreateCell = null"
                  />
                </form>

                <div v-if="isMobile" class="sch-cell-dots">
                  <span
                    v-for="occ in (occurrencesByDate[cell.dateKey] || []).slice(0, 4)"
                    :key="occ.key"
                    class="sch-cell-dot"
                    :class="[pillTone(occ.item), { done: occ.item.done || occ.entry.status === 'done' }]"
                  />
                </div>

                <div v-else class="sch-cell-pills">
                  <button
                    v-for="occ in (occurrencesByDate[cell.dateKey] || []).slice(0, 3)"
                    :key="occ.key"
                    type="button"
                    draggable="true"
                    class="sch-cal-pill"
                    :class="[pillTone(occ.item), { done: occ.item.done || occ.entry.status === 'done', conflict: occ.conflict, selected: selectedKey === occ.key }]"
                    @dragstart="startDrag(occ.item.id, occ.entry)"
                    @click.stop="emit('selectOccurrence', occ.item, occ.entry)"
                  >
                    <span v-if="occ.startTime" class="sch-pill-time">{{ occ.startTime }}</span>
                    <span class="sch-pill-title">{{ occ.item.title }}</span>
                  </button>
                  <span v-if="(occurrencesByDate[cell.dateKey] || []).length > 3" class="sch-cell-more">
                    +{{ (occurrencesByDate[cell.dateKey] || []).length - 3 }}
                  </span>
                </div>
              </div>
            </div>
          </div>

          <!-- Mobile selected-day list under month grid -->
          <div v-if="isMobile" class="sch-mobile-day">
            <div class="sch-mobile-day-head">
              <strong>{{ formatHumanDate(cursorDate, todayKey, locale) }}</strong>
              <small>{{ cursorDate }} {{ weekdayShort(cursorDate, locale) }}</small>
              <span class="sch-pane-count">{{ selectedDayOccurrences.length }}</span>
            </div>
            <form class="sch-mobile-day-add" @submit.prevent="submitMobileDay">
              <input v-model="mobileDayTitle" :placeholder="tr('在 {0} 快速添加...', [formatHumanDate(cursorDate, todayKey, locale)])" />
              <button type="submit" class="sch-primary-btn sm" :disabled="!mobileDayTitle.trim()">{{ tr('添加') }}</button>
            </form>
            <div class="sch-mobile-day-rows">
              <div v-if="!selectedDayOccurrences.length" class="sch-muted-center">{{ tr('当天暂无安排') }}</div>
              <div
                v-for="occ in selectedDayOccurrences"
                :key="occ.key"
                class="sch-agenda-row"
                :class="{ completed: occ.item.done || occ.entry.status === 'done' }"
                @click="emit('selectOccurrence', occ.item, occ.entry)"
              >
                <PriorityCheck
                  :priority="occ.item.priority"
                  :completed="occ.item.done || occ.entry.status === 'done'"
                  size="sm"
                  @toggle="emit('toggleComplete', occ.item, occ.entry)"
                />
                <span class="sch-row-title">{{ occ.item.title }}</span>
                <span v-if="occ.startTime" class="sch-time-chip">{{ occ.startTime }}{{ occ.endTime ? '-' + occ.endTime : '' }}</span>
              </div>
            </div>
          </div>
        </div>

        <!-- Week / Day Timegrid -->
        <div v-else-if="subView === 'week' || subView === 'day'" class="sch-timegrid-wrap">
          <div class="sch-timegrid-scroller">
            <div class="sch-timegrid-inner" :class="{ wide: isMobile && subView === 'week' }">
              <!-- All-day header -->
              <div
                class="sch-allday-row"
                :style="{ gridTemplateColumns: `54px repeat(${subView === 'week' ? 7 : 1}, minmax(0, 1fr))` }"
              >
                <div class="sch-hour-gutter">{{ tr('全天') }}</div>
                <div
                  v-for="dk in (subView === 'week' ? weekDays : [cursorDate])"
                  :key="dk"
                  class="sch-allday-col"
                  :class="{ today: dk === todayKey, 'drag-over': dragOverTarget === `allday:${dk}` }"
                  @dragover.prevent="dragOverTarget = `allday:${dk}`"
                  @dragleave="clearDragOver(`allday:${dk}`)"
                  @drop="dropOn(dk)"
                >
                  <div class="sch-col-head">
                    <span>{{ weekdayShort(dk, locale) }}</span>
                    <span class="sch-cell-num" :class="{ today: dk === todayKey }">{{ parseDayKey(dk).getDate() }}</span>
                  </div>
                  <button
                    v-for="occ in (occurrencesByDate[dk] || []).filter(o => o.allDay)"
                    :key="occ.key"
                    type="button"
                    draggable="true"
                    class="sch-cal-pill"
                    :class="[pillTone(occ.item), { done: occ.item.done || occ.entry.status === 'done', selected: selectedKey === occ.key }]"
                    @dragstart="startDrag(occ.item.id, occ.entry)"
                    @click="emit('selectOccurrence', occ.item, occ.entry)"
                  >
                    <span class="sch-pill-title">{{ occ.item.title }}</span>
                  </button>
                </div>
              </div>

              <!-- Hourly grid -->
              <div class="sch-hours-scroll">
                <div
                  class="sch-hours-grid"
                  :style="{
                    gridTemplateColumns: `54px repeat(${subView === 'week' ? 7 : 1}, minmax(0, 1fr))`,
                    height: `${HOURS.length * HOUR_HEIGHT}px`,
                  }"
                >
                  <div class="sch-hour-labels">
                    <div v-for="h in HOURS" :key="h" class="sch-hour-label">{{ String(h).padStart(2, '0') }}:00</div>
                  </div>

                  <div
                    v-for="dk in (subView === 'week' ? weekDays : [cursorDate])"
                    :key="dk"
                    class="sch-day-col"
                  >
                    <div
                      v-for="h in HOURS"
                      :key="h"
                      class="sch-hour-slot"
                      :class="{ 'drag-over': dragOverTarget === `${dk}@${h}` }"
                      @click="openCellCreate(dk, `${String(h).padStart(2, '0')}:00`)"
                      @dragover.prevent="dragOverTarget = `${dk}@${h}`"
                      @dragleave="clearDragOver(`${dk}@${h}`)"
                      @drop="dropOn(dk, `${String(h).padStart(2, '0')}:00`)"
                    >
                      <form
                        v-if="quickCreateCell?.dateKey === dk && quickCreateCell.startTime === `${String(h).padStart(2, '0')}:00`"
                        class="sch-slot-form"
                        @submit.prevent="commitCellCreate"
                        @click.stop
                      >
                        <input
                          v-model="quickCreateTitle"
                          autofocus
                          :placeholder="`${String(h).padStart(2, '0')}:00 ${tr('新建...')}`"
                          @blur="commitCellCreate"
                          @keydown.esc="quickCreateCell = null"
                        />
                      </form>
                    </div>

                    <div
                      v-if="dk === todayKey && nowFloat >= 7 && nowFloat <= 24"
                      class="sch-now-line"
                      :style="{ top: `${nowLineTop}px` }"
                    >
                      <span class="sch-now-dot" />
                    </div>

                    <button
                      v-for="(occ, idx) in (occurrencesByDate[dk] || []).filter(o => !o.allDay)"
                      :key="occ.key"
                      type="button"
                      draggable="true"
                      class="sch-time-block"
                      :class="[pillTone(occ.item), { done: occ.item.done || occ.entry.status === 'done', conflict: occ.conflict, selected: selectedKey === occ.key }]"
                      :style="blockGeometry(occ, (occurrencesByDate[dk] || []).filter(o => !o.allDay), idx)"
                      @dragstart="startDrag(occ.item.id, occ.entry)"
                      @click.stop="emit('selectOccurrence', occ.item, occ.entry)"
                    >
                      <span class="sch-block-time">{{ occ.startTime }}{{ occ.endTime ? `-${occ.endTime}` : '' }}</span>
                      <span class="sch-block-title">{{ occ.item.title }}</span>
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>

        <!-- Agenda Stream -->
        <div v-else class="sch-agenda-stream">
          <div v-for="dk in agendaDays" :key="dk" class="sch-agenda-day">
            <template v-if="(occurrencesByDate[dk] || []).length">
              <div class="sch-agenda-day-head" :class="{ today: dk === todayKey }">
                <strong>{{ formatHumanDate(dk, todayKey, locale) }}</strong>
                <span>{{ dk }} · {{ weekdayShort(dk, locale) }}</span>
              </div>
              <div class="sch-agenda-card">
                <div
                  v-for="occ in occurrencesByDate[dk]"
                  :key="occ.key"
                  class="sch-agenda-row"
                  :class="{ completed: occ.item.done || occ.entry.status === 'done', selected: selectedKey === occ.key }"
                  @click="emit('selectOccurrence', occ.item, occ.entry)"
                >
                  <PriorityCheck
                    :priority="occ.item.priority"
                    :completed="occ.item.done || occ.entry.status === 'done'"
                    size="sm"
                    @toggle="emit('toggleComplete', occ.item, occ.entry)"
                  />
                  <span class="sch-row-title">{{ occ.item.title }}</span>
                  <span v-if="occ.conflict" class="sch-badge danger">{{ tr('冲突') }}</span>
                  <span v-if="(occ.item.actions || []).some(a => a.executorKind !== 'reminder')" class="sch-badge ai"><Bot :size="11" /></span>
                  <span class="sch-time-chip">{{ occ.allDay ? tr('全天') : `${occ.startTime}${occ.endTime ? '-' + occ.endTime : ''}` }}</span>
                </div>
              </div>
            </template>
          </div>
          <div v-if="agendaDays.every(dk => !(occurrencesByDate[dk] || []).length)" class="sch-empty-state">
            <div class="sch-empty-title">{{ tr('未来 14 天暂无日历安排') }}</div>
            <p>{{ tr('可从右侧未排期栏拖拽任务，或切换到月/周视图点击时段创建。') }}</p>
          </div>
        </div>
      </div>

      <!-- Unscheduled Drawer -->
      <aside v-if="unscheduledOpen" class="sch-unscheduled" :class="{ overlay: isCompact }">
        <div class="sch-unsched-head">
          <span>{{ tr('未排期事项') }} ({{ unscheduledItems.length }})</span>
          <button type="button" class="sch-icon-btn sm" @click="unscheduledOpen = false"><X :size="14" /></button>
        </div>
        <div class="sch-unsched-list">
          <p v-if="!unscheduledItems.length" class="sch-muted-center">{{ tr('所有事项均已排期') }}</p>
          <div
            v-for="item in unscheduledItems"
            :key="item.id"
            draggable="true"
            class="sch-unsched-card"
            @dragstart="startDrag(item.id)"
            @click="emit('selectOccurrence', item)"
          >
            <span class="sch-unsched-title">{{ item.title }}</span>
            <button
              type="button"
              class="sch-ghost-btn sm"
              :title="tr('排到今天')"
              @click.stop="emit('reschedule', { item, dateKey: todayKey })"
            >
              <CalendarPlus :size="12" />{{ tr('今天') }}
            </button>
          </div>
        </div>
      </aside>
    </div>
  </section>
</template>
