<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, watch } from 'vue'
import { CalendarClock, Check, ChevronLeft, ChevronRight, Circle, Plus, X } from 'lucide-vue-next'
import { t as tr, useI18n } from '@/i18n'
import type { AgendaEntry, AgendaItem } from '@/kernel/journal.generated'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import ItemEditor from './schedule/ItemEditor.vue'
import ItemDetail from './schedule/ItemDetail.vue'
import { conflicts, covers, dayOf, entryDay, localZone, newItem, shiftDay, suggestSlot } from './schedule/planning'
import './schedule/schedule.css'

const schedule = useScheduleStore()
const stage = useStageStore()
const studio = useStudioStore()
const { locale } = useI18n()
const now = ref(new Date())
const today = computed(() => dayOf(now.value))
const selected = ref(today.value)
const editor = ref<AgendaItem>()
const expanded = ref('')
const error = ref('')
const scroller = ref<HTMLElement>()
const tab = ref('today')
const tabs = { today: '今日', inbox: '收集箱', week: '最近七天', calendar: '日历', tracking: '跟进', pending: '待确认', done: '已完成', all: '全部' }
const owners: Record<string, string> = { me: '我', shared: '共同完成', assistant: '小明' }
const pending = (id: string) => schedule.agenda.runs[id]?.some(run => run.status === 'uncertain' || (run.status === 'running' && Object.keys(run.approvals || {}).length))
const pendingCount = computed(() => schedule.items.filter(item => pending(item.id)).length)
const date = computed(() => new Date(selected.value + 'T00:00'))
const month = computed(() => new Date(date.value.getFullYear(), date.value.getMonth(), 1))
const calendarDays = computed(() => Array.from({ length: 42 }, (_, index) => shiftDay(month.value, index - (month.value.getDay() + 6) % 7)))
const activeEntries = computed(() => schedule.entries.filter(entry => {
  const item = schedule.agenda.items[entry.itemId]
  return item && !item.done && !item.deleted && !entry.status
}))
const conflictsSet = computed(() => conflicts(activeEntries.value))
const dates = computed(() => new Set(calendarDays.value.filter(date =>
  activeEntries.value.some(entry => covers(entry, dayOf(date), dayOf(shiftDay(date, 1))))).map(dayOf)))
const overdue = computed(() => new Set(schedule.items.filter(item => {
  const due = item.schedule.slot.due
  if (item.done || item.schedule.repeat || !due) return false
  if (due.length === 10) return due < today.value
  const entry = activeEntries.value.find(entry => entry.itemId === item.id)
  if (entry?.due) return new Date(entry.due) < now.value
  if (item.schedule.timezone === localZone) return new Date(due) < now.value
  return due.slice(0, 10) < dayOf(shiftDay(now.value, -1))
}).map(item => item.id)))
const failedToday = computed(() => schedule.items.filter(item => {
  const latest = schedule.agenda.runs[item.id]?.[0]
  return !item.done && latest?.status === 'failed' && dayOf(new Date(latest.finishedAt || latest.startedAt)) === today.value
}).length)
const progress = computed(() => {
  const counts: Record<string, { done: number, total: number }> = {}
  for (const child of schedule.items) {
    if (!child.parentId) continue
    const count = counts[child.parentId] ||= { done: 0, total: 0 }
    count.total++
    if (child.done) count.done++
  }
  return counts
})
const phases: Record<string, string> = {
  frozen: '迁移暂停，系统会自动重试', returning: '正在交还原调度器', waiting: '等待迁移', legacy: '原调度器管理',
}
const completedToday = computed(() =>
  schedule.items.filter(item => item.done && dayOf(new Date(item.completedAt || item.updatedAt)) === today.value).length +
  schedule.items.reduce((count, item) => count + Object.values(item.exceptions || {}).filter(exception =>
    exception.status === 'done' && dayOf(new Date(exception.at)) === today.value).length, 0))

interface Row { item: AgendaItem, entry?: AgendaEntry, key: string }
const rows = computed(() => {
  const result: Row[] = []
  const add = (item: AgendaItem, entry?: AgendaEntry) => result.push({ item, entry, key: item.id + '/' + (entry?.position ?? '') })
  if (['today', 'week', 'calendar'].includes(tab.value)) {
    const start = tab.value === 'calendar' ? selected.value : today.value
    const end = dayOf(shiftDay(new Date(start + 'T00:00'), tab.value === 'week' ? 7 : 1))
    for (const entry of activeEntries.value) {
      if (covers(entry, start, end)) add(schedule.agenda.items[entry.itemId], entry)
    }
    if (tab.value === 'today') {
      for (const item of schedule.items) {
        if (item.done || result.some(row => row.item.id === item.id)) continue
        const latest = schedule.agenda.runs[item.id]?.[0]
        const next = item.actions.some(action => action.nextAt && dayOf(new Date(action.nextAt)) === today.value)
        if (pending(item.id) || overdue.value.has(item.id) || next || (latest && dayOf(new Date(latest.startedAt)) === today.value)) add(item)
      }
    }
    return result.sort((left, right) => (left.entry?.at || '~').localeCompare(right.entry?.at || '~'))
  }
  for (const item of schedule.items) {
    if (tab.value === 'done') {
      if (item.done) add(item)
      else for (const [position, occurrence] of Object.entries(item.exceptions || {})) {
        if (occurrence.status === 'done') add(item, { ...occurrence, position: Number(position), itemId: item.id })
      }
      continue
    }
    if (item.done && !(tab.value === 'pending' && pending(item.id))) continue
    if (tab.value === 'inbox' && (item.schedule.slot.start || item.schedule.slot.due || item.actions.length)) continue
    if (tab.value === 'tracking' && !item.actions.length && item.owner === 'me' && !progress.value[item.id]) continue
    if (tab.value === 'pending' && !pending(item.id)) continue
    add(item)
  }
  return result.sort((left, right) => right.item.updatedAt.localeCompare(left.item.updatedAt))
})

const plan = computed(() => {
  const blocked = new Set([...conflictsSet.value].map(entry => entry.itemId))
  const candidate = schedule.items.filter(item => !item.done && !item.schedule.repeat && item.owner !== 'assistant' &&
    item.schedule.timezone === localZone && !progress.value[item.id] && (!item.schedule.slot.start ||
      item.schedule.slot.start.slice(0, 10) < today.value || blocked.has(item.id)))
    .sort((left, right) => Number(blocked.has(right.id)) - Number(blocked.has(left.id)) ||
      (left.schedule.slot.due || '~').localeCompare(right.schedule.slot.due || '~'))[0]
  if (!candidate) return
  const slot = candidate.schedule.slot
  const duration = slot.end && slot.start ? (Date.parse(slot.end) - Date.parse(slot.start)) / 60000 : 30
  const deadline = slot.due && slot.due.length === 10 ? slot.due + 'T23:59' : slot.due
  const proposal = suggestSlot(activeEntries.value.filter(entry => entry.itemId !== candidate.id), now.value, duration, deadline)
  return { candidate, proposal }
})

function shiftMonth(delta: number) {
  selected.value = dayOf(new Date(month.value.getFullYear(), month.value.getMonth() + delta, 1))
}

function edit(item: AgendaItem) {
  editor.value = item
  error.value = ''
  if (scroller.value) scroller.value.scrollTop = 0
}

function showItem(id: string) {
  editor.value = undefined
  tab.value = schedule.agenda.items[id]?.done ? 'done' : 'all'
  expanded.value = id + '/'
  void nextTick(() => scroller.value?.querySelector<HTMLElement>('.open-item[aria-expanded=true]')?.scrollIntoView?.({ block: 'start' }))
}

function changeTab(name: string) {
  tab.value = name
  expanded.value = error.value = ''
  if (scroller.value) scroller.value.scrollTop = 0
}

async function complete(row: Row) {
  const { item, entry } = row
  error.value = ''
  try {
    if (item.done) await schedule.command('reopen', item)
    else if (entry && item.schedule.repeat) await schedule.command('occurrence', item, { operation: 'done', position: entry.position })
    else await schedule.command('complete', item)
    expanded.value = ''
  } catch (cause) { error.value = String(cause) }
}

function displayTime(entry: AgendaEntry) {
  if (entry.status === 'done') return new Date(entry.at).toLocaleDateString(locale.value)
  const value = entry.slot.start || entry.slot.due || ''
  const time = value.length === 10 ? tr('全天') : new Date(entry.at).toLocaleTimeString(locale.value, { hour: '2-digit', minute: '2-digit', hour12: false })
  return (entryDay(entry) !== today.value ? entryDay(entry).slice(5) + ' · ' : '') + time
}

watch(() => stage.scheduleSeed, seed => {
  if (!seed) return
  if (seed.pending) { editor.value = undefined; changeTab('pending') }
  else if (seed.itemId) showItem(seed.itemId)
  else edit(newItem(seed))
  stage.scheduleSeed = null
}, { immediate: true })

watch([today, () => tab.value === 'calendar' ? dayOf(month.value) : '', () => schedule.agenda.seq], () => {
  const from = tab.value === 'calendar' ? shiftDay(calendarDays.value[0], -1) : shiftDay(now.value, -31)
  const until = tab.value === 'calendar' ? shiftDay(calendarDays.value[41], 2) : shiftDay(now.value, 15)
  void schedule.loadWindow(from, until, !studio.wsConnected)
}, { immediate: true })

const timer = setInterval(() => {
  now.value = new Date()
  if (!document.hidden && (!studio.wsConnected || schedule.transfers.length)) void schedule.refresh(true)
}, 30000)
onUnmounted(() => clearInterval(timer))
</script>

<template>
  <section class="schedule-ui schedule-stage">
    <header class="row">
      <h2><CalendarClock :size="18" />{{ tr('日程') }}</h2>
      <button v-if="!editor" class="primary" @click="edit(newItem(tab === 'calendar' ? { due: selected } : {}))"><Plus :size="15" />{{ tr('新建事项') }}</button>
      <button :aria-label="tr('关闭日程')" @click="stage.closeSchedule()"><X :size="17" /></button>
    </header>
    <nav v-if="!editor" :aria-label="tr('日程视图')">
      <button v-for="(label, key) in tabs" :key="key" :aria-pressed="tab === key" @click="changeTab(key)">
        {{ tr(label) }}<b v-if="key === 'pending' && pendingCount">{{ pendingCount }}</b>
      </button>
    </nav>
    <div ref="scroller" class="scroll">
      <div class="content main-content">
        <div v-if="error || schedule.error" class="row danger" role="alert">
          {{ error || schedule.error }}
          <button @click="error = ''; schedule.refresh(true)">{{ tr('刷新') }}</button>
        </div>
        <ItemEditor v-if="editor" :key="editor.id + editor.updatedAt" :draft="editor" @close="editor = undefined" @saved="showItem" />
        <template v-else>
          <section v-if="schedule.transfers.length && ['tracking', 'all'].includes(tab)" class="card">
            <h3>{{ tr('原有定时任务') }}</h3>
            <p v-for="transfer in schedule.transfers" :key="transfer.id">
              {{ transfer.name }} · {{ tr(phases[transfer.phase]) }} · {{ transfer.enabled ? tr('启用') : tr('已停用') }}
            </p>
          </section>
          <template v-if="tab === 'today'">
            <div class="row summary">
              <h2>{{ now.toLocaleDateString(locale, { month: 'long', day: 'numeric', weekday: 'short' }) }}</h2>
              <small>{{ tr('今天完成 {0} 项', [completedToday]) }}</small>
              <small v-if="overdue.size" class="danger">{{ tr('已逾期 {0} 项', [overdue.size]) }}</small>
              <small v-if="failedToday" class="danger">{{ tr('最近执行失败 {0} 项', [failedToday]) }}</small>
              <small v-if="pendingCount">{{ tr('待确认 {0} 项', [pendingCount]) }}</small>
            </div>
            <section v-if="plan" class="plan row">
              <strong>{{ plan.candidate.title }}</strong>
              <button v-if="plan.proposal" @click="edit({ ...plan.candidate, schedule: { ...plan.candidate.schedule, slot: { ...plan.candidate.schedule.slot, ...plan.proposal } } })">
                {{ tr('建议安排在 {0}', [plan.proposal.start.replace('T', ' ')]) }}
              </button>
              <button v-else @click="edit(plan.candidate)">{{ tr('重新安排') }}</button>
            </section>
          </template>
          <section v-if="tab === 'calendar'" class="card">
            <div class="row">
              <h2>{{ month.toLocaleDateString(locale, { year: 'numeric', month: 'long' }) }}</h2>
              <button :aria-label="tr('上个月')" @click="shiftMonth(-1)"><ChevronLeft :size="16" /></button>
              <button @click="selected = today">{{ tr('今天') }}</button>
              <button :aria-label="tr('下个月')" @click="shiftMonth(1)"><ChevronRight :size="16" /></button>
            </div>
            <div class="calendar">
              <small v-for="day in calendarDays.slice(0, 7)" :key="day.getDay()">{{ day.toLocaleDateString(locale, { weekday: 'narrow' }) }}</small>
              <button v-for="day in calendarDays" :key="dayOf(day)" :aria-label="dayOf(day)" :aria-pressed="selected === dayOf(day)"
                :class="{ dim: day.getMonth() !== month.getMonth(), marked: dates.has(dayOf(day)) }" @click="selected = dayOf(day)">
                {{ day.getDate() }}
              </button>
            </div>
          </section>
          <article v-for="row in rows" :key="row.key" class="card agenda-row">
            <div class="row">
              <button v-if="!row.entry?.status && (!row.item.schedule.repeat || row.entry)" class="check-item"
                :disabled="schedule.busy" :aria-label="row.item.done ? tr('重新打开') : tr('标为完成')" @click="complete(row)">
                <Check v-if="row.item.done" :size="18" /><Circle v-else :size="18" />
              </button>
              <button class="open-item" :aria-expanded="expanded === row.key" @click="expanded = expanded === row.key ? '' : row.key">
                <small v-if="row.entry">{{ displayTime(row.entry) }}</small>
                <strong>{{ row.item.title }}</strong>
                <small v-if="progress[row.item.id]">{{ tr('子事项 {0}/{1}', [progress[row.item.id].done, progress[row.item.id].total]) }}</small>
                <small v-if="overdue.has(row.item.id)" class="danger">{{ tr('已逾期') }}</small>
                <small v-if="row.entry && conflictsSet.has(row.entry)" class="danger">{{ tr('时间冲突') }}</small>
                <small v-if="pending(row.item.id)" class="danger">{{ tr('待确认') }}</small>
                <small v-else>{{ tr(owners[row.item.owner]) }}</small>
                <ChevronRight :size="16" />
              </button>
            </div>
            <p v-if="row.item.parentId">{{ tr('父事项') }} · {{ schedule.agenda.items[row.item.parentId]?.title }}</p>
            <template v-if="tab === 'tracking' && expanded !== row.key">
              <p v-for="action in row.item.actions" :key="action.id">
                {{ action.name !== row.item.title ? action.name + ' · ' : '' }}{{ !action.enabled ? tr('已停用') : action.nextAt ? tr('下次执行时间（本地）{0}', [new Date(action.nextAt).toLocaleString(locale)]) : tr('没有未来触发时间，请检查事项时间') }}
                <span v-if="action.watch"> · {{ action.lastSuccess ? tr('上次成功距今 {0} 分钟', [Math.max(0, Math.floor((now.getTime() - Date.parse(action.lastSuccess)) / 60000))]) : tr('尚未成功') }}</span>
              </p>
            </template>
            <p v-if="expanded !== row.key && schedule.agenda.runs[row.item.id]?.length" class="latest">
              {{ schedule.agenda.runs[row.item.id][0].error || schedule.agenda.runs[row.item.id][0].summary || tr('运行中') }}
            </p>
            <ItemDetail v-if="expanded === row.key" :item="row.item" :entry="row.entry" @edit="edit" @select="showItem" />
          </article>
          <p v-if="!rows.length && !schedule.error && !(schedule.transfers.length && ['tracking', 'all'].includes(tab))" class="empty">{{ tab === 'today' ? tr('今天没有安排') : tr('暂无事项') }}</p>
        </template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.schedule-stage { flex: 1; display: flex; flex-direction: column; min-width: 0; min-height: 0; padding-top: calc(var(--topbar-height) + var(--safe-top, 0px)); }
header, nav, .main-content { width: 100%; max-width: 900px; margin-inline: auto; padding: 10px 18px; box-sizing: border-box; }
nav { display: flex; gap: 4px; overflow-x: auto; flex-shrink: 0; }
nav button { flex: none; }
nav b { min-width: 1em; }
.schedule-stage :is(.open-item, nav button, .calendar button, .check-item) { background: transparent; border-color: transparent; }
.schedule-stage :is(nav button[aria-pressed=true], .calendar button[aria-pressed=true]) { color: var(--accent-color); background: var(--accent-soft); }
nav button, .calendar button, .check-item, .open-item { flex-wrap: nowrap; white-space: nowrap; }
nav button[aria-pressed=true], .calendar button[aria-pressed=true] { font-weight: 600; }
.scroll { overflow-y: auto; padding-bottom: calc(48px + var(--safe-bottom, 0px)); }
.summary { padding-block: 10px; }
.plan { padding: 12px 15px; border-radius: 16px; background: var(--accent-soft); }
.calendar { display: grid; grid-template-columns: repeat(7, minmax(0,1fr)); text-align: center; gap: 3px; }
.calendar button { position: relative; padding: 0; min-height: 44px; }
.marked::after { content: ''; position: absolute; bottom: 4px; width: 4px; height: 4px; border-radius: 50%; background: var(--accent-color); }
.dim { opacity: .52; }
.agenda-row { padding: 9px 14px; gap: 5px; }
.open-item { flex: 1; min-width: 0; text-align: start; font-size: var(--ui-font-control); }
.open-item strong { white-space: normal; flex: 1; min-width: 0; }
.open-item[aria-expanded=true] svg { transform: rotate(90deg); }
.latest { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; padding: 0 8px 6px; }
.empty { text-align: center; padding: 54px 8px; }
@media (max-width: 600px) {
  header, nav, .main-content { padding-inline: 10px; }
  nav { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); }
  .schedule-stage nav button { padding: 4px 0; gap: 2px; white-space: normal; }
  .schedule-stage .agenda-row { padding-inline: 6px; }
  .open-item { flex-wrap: wrap; justify-content: flex-start; }
  .open-item strong { flex-basis: 52%; }
}
</style>
