import type { AgendaAction, AgendaEntry, AgendaItem, AgendaSlot } from '@/kernel/journal.generated'
import type { ScheduleSeed } from '@/stores/stageStore'
import { t } from '@/i18n'

export const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

export type AgendaPriority = 0 | 1 | 2 | 3

export type ScheduleViewId =
  | 'today'
  | 'week'
  | 'inbox'
  | 'calendar'
  | 'tracking'
  | 'pending'
  | 'done'
  | 'all'

export type ScheduleSelection =
  | { kind: 'view'; id: ScheduleViewId }
  | { kind: 'tag'; tag: string }

export type ScheduleSortBy = 'default' | 'priority' | 'due' | 'updated'

export type CalendarSubView = 'month' | 'week' | 'day' | 'agenda'

export type AIScheduleIntent = 'organize_inbox' | 'time_block' | 'breakdown' | 'create_watch'

export const PRIORITY_META: Record<AgendaPriority, { label: string; short: string; colorVar: string }> = {
  0: { label: '无优先级', short: '无', colorVar: 'var(--ink-muted)' },
  1: { label: '低优先级', short: '低', colorVar: 'var(--accent-color)' },
  2: { label: '中优先级', short: '中', colorVar: 'var(--warn)' },
  3: { label: '高优先级', short: '高', colorVar: 'var(--danger)' },
}

export function normalizePriority(value?: number): AgendaPriority {
  if (value === 1 || value === 2 || value === 3) return value
  return 0
}

export function localTime(date: Date) {
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}

export function dayOf(date: Date) {
  return localTime(date).slice(0, 10)
}

export function parseDayKey(dayKey: string) {
  const [y, m, d] = dayKey.split('-').map(Number)
  return new Date(y, (m || 1) - 1, d || 1)
}

export function shiftDay(date: Date, days: number) {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate() + days)
}

export function addDaysKey(dayKey: string, days: number) {
  return dayOf(shiftDay(parseDayKey(dayKey), days))
}

export function entryDay(entry: AgendaEntry) {
  const wall = entry.slot.start || entry.slot.due || ''
  return wall.length === 10 ? wall : dayOf(new Date(entry.at))
}

export function dueDay(entry: AgendaEntry) {
  return entry.slot.due?.length === 10 ? entry.slot.due : entry.due ? dayOf(new Date(entry.due)) : ''
}

export function covers(entry: AgendaEntry, start: string, end: string) {
  const day = entryDay(entry)
  const due = dueDay(entry)
  if ((day >= start && day < end) || (due >= start && due < end)) return true
  if (day >= start || !entry.end) return false
  return entry.slot.end?.length === 10 ? entry.slot.end > start : new Date(entry.end) > new Date(start + 'T00:00')
}

export function monthGridDays(year: number, monthIndex: number) {
  const first = new Date(year, monthIndex, 1)
  const offset = (first.getDay() + 6) % 7
  return Array.from({ length: 42 }, (_, index) => {
    const date = shiftDay(first, index - offset)
    return {
      date,
      dateKey: dayOf(date),
      day: date.getDate(),
      inCurrentMonth: date.getMonth() === monthIndex,
    }
  })
}

export function weekDaysOf(dayKey: string) {
  const date = parseDayKey(dayKey)
  const mondayOffset = (date.getDay() + 6) % 7
  const monday = shiftDay(date, -mondayOffset)
  return Array.from({ length: 7 }, (_, i) => dayOf(shiftDay(monday, i)))
}

export function formatHumanDate(dayKey: string, todayKey: string, locale = 'zh-CN') {
  if (!dayKey) return ''
  if (dayKey === todayKey) return t('今天')
  if (dayKey === addDaysKey(todayKey, 1)) return t('明天')
  if (dayKey === addDaysKey(todayKey, -1)) return t('昨天')
  if (dayKey === addDaysKey(todayKey, 2)) return t('后天')
  const d = parseDayKey(dayKey)
  const sameYear = d.getFullYear() === parseDayKey(todayKey).getFullYear()
  return d.toLocaleDateString(locale, sameYear ? { month: 'short', day: 'numeric' } : { year: 'numeric', month: 'short', day: 'numeric' })
}

export function weekdayShort(dayKey: string, locale = 'zh-CN') {
  return parseDayKey(dayKey).toLocaleDateString(locale, { weekday: 'short' })
}

export function formatWallTime(wall?: string) {
  if (!wall || wall.length <= 10) return ''
  return wall.slice(11, 16)
}

export function formatSlotLabel(slot: AgendaSlot, todayKey: string, locale = 'zh-CN') {
  const primary = slot.start || slot.due || ''
  if (!primary) return ''
  const day = primary.slice(0, 10)
  const dayLabel = formatHumanDate(day, todayKey, locale)
  const startTime = formatWallTime(slot.start)
  const endTime = formatWallTime(slot.end)
  const dueTime = formatWallTime(slot.due)
  if (slot.start) {
    if (startTime && endTime && slot.end?.slice(0, 10) === day) {
      return `${dayLabel} ${startTime}-${endTime}`
    }
    if (startTime) return `${dayLabel} ${startTime}`
    return `${dayLabel} · ${t('全天')}`
  }
  return `${t('截止')} ${dayLabel}${dueTime ? ' ' + dueTime : ''}`
}

export function isItemOverdue(item: AgendaItem, activeEntries: AgendaEntry[], now: Date, todayKey: string) {
  const due = item.schedule?.slot?.due
  if (item.done || item.schedule?.repeat || !due) return false
  if (due.length === 10) return due < todayKey
  const entry = activeEntries.find(e => e.itemId === item.id)
  if (entry?.due) return new Date(entry.due) < now
  if (item.schedule?.timezone === localZone) return new Date(due) < now
  return due.slice(0, 10) < dayOf(shiftDay(now, -1))
}

export interface ParsedPlan {
  title: string
  slot: AgendaSlot
  repeat: string
  priority: AgendaPriority
  tags: string[]
  remind: boolean
  watch: boolean
  dateLabel: string
}

export function parsePlan(text: string, now = new Date()): ParsedPlan | undefined {
  let working = text.trim()
  if (!working) return undefined

  const tags: string[] = []
  working = working.replace(/#([\u4e00-\u9fa5A-Za-z0-9_-]{1,24})/g, (_, tagName: string) => {
    if (!tags.includes(tagName)) tags.push(tagName)
    return ' '
  })

  let priority: AgendaPriority = 0
  working = working.replace(/(?:^|\s)(!高|!重要|!!!)(?=\s|$)/g, () => {
    priority = 3
    return ' '
  })
  working = working.replace(/(?:^|\s)(!中|!!)(?=\s|$)/g, () => {
    if (priority === 0) priority = 2
    return ' '
  })
  working = working.replace(/(?:^|\s)(!低|!)(?=\s|$)/g, () => {
    if (priority === 0) priority = 1
    return ' '
  })

  const day = working.match(/大后天|今天|今日|明天|明日|后天|每天|每周[一二三四五六日天]|(?:下|本)?周[一二三四五六日天]|\d{4}-\d{2}-\d{2}|\d{1,2}月\d{1,2}[日号]?|\btoday\b|\btomorrow\b/i)?.[0]
  const rangeMatch = working.match(/(\d{1,2})[:：]([0-5]\d)\s*[-~至到]\s*(\d{1,2})[:：]([0-5]\d)/)
  const clock = rangeMatch
    ? null
    : working.match(/(上午|下午|中午|晚上|早上)?\s*(\d{1,2}|[一二两三四五六七八九十]{1,2})(?:[:：]([0-5]\d)|[点时](半|[0-5]?\d分?)?)/)

  const hasDateOrTime = Boolean(day || rangeMatch || clock)
  if (!hasDateOrTime && priority === 0 && tags.length === 0) return undefined

  let slot: AgendaSlot = {}
  let repeat = ''
  if (hasDateOrTime) {
    let date = shiftDay(now, 0)
    if (day === '明天' || day === '明日' || day?.toLowerCase() === 'tomorrow') date = shiftDay(now, 1)
    else if (day === '后天') date = shiftDay(now, 2)
    else if (day === '大后天') date = shiftDay(now, 3)
    else if (day?.includes('周')) {
      const weekday = '一二三四五六日天'.indexOf(day.slice(-1))
      const diff = Math.min(weekday, 6) - (now.getDay() + 6) % 7
      date = shiftDay(now, diff + (day.startsWith('下') || (!day.startsWith('本') && diff < 0) ? 7 : 0))
    } else if (day?.includes('月')) {
      const [month, number] = day.split(/[月日号]/).map(Number)
      date = new Date(now.getFullYear(), month - 1, number)
      if (date.getMonth() !== month - 1 || date.getDate() !== number) return undefined
    } else if (day?.includes('-')) {
      date = new Date(day + 'T00:00')
      if (!Number.isFinite(date.getTime()) || dayOf(date) !== day) return undefined
    }
    const dayStr = dayOf(date)

    if (rangeMatch) {
      const h1 = Number(rangeMatch[1])
      const m1 = rangeMatch[2]
      const h2 = Number(rangeMatch[3])
      const m2 = rangeMatch[4]
      if (h1 > 23 || h2 > 23) return undefined
      const startStr = `${dayStr}T${String(h1).padStart(2, '0')}:${m1}`
      const endStr = `${dayStr}T${String(h2).padStart(2, '0')}:${m2}`
      slot = endStr > startStr ? { start: startStr, end: endStr } : { start: startStr }
    } else if (clock) {
      const digits = '零一二三四五六七八九'
      const raw = clock[2].replace('两', '二')
      let hour = Number(raw)
      if (!Number.isFinite(hour)) hour = raw.startsWith('十') ? 10 + (raw.length === 1 ? 0 : digits.indexOf(raw[1])) : digits.indexOf(raw)
      if (hour < 0 || hour > 23) return undefined
      if (clock[1] && /下午|中午|晚上/.test(clock[1]) && hour < 12) hour += 12
      const minutes = clock[3] || (clock[4] === '半' ? '30' : clock[4]?.replace('分', '') || '00')
      const when = `${dayStr}T${String(hour).padStart(2, '0')}:${minutes.padStart(2, '0')}`
      slot = /截止|到期/.test(working) ? { due: when } : { start: when }
    } else {
      slot = /截止|到期/.test(working) ? { due: dayStr } : { start: dayStr }
    }
    repeat = day === '每天' ? 'daily' : day?.startsWith('每周') ? 'weekly' : ''
  }

  const remind = /提醒我/.test(text)
  const watch = /持续关注|帮我盯|每天检查|持续跟进/.test(text)
  const cleanTitle = working
    .replace(day || '', '')
    .replace(rangeMatch?.[0] || '', '')
    .replace(clock?.[0] || '', '')
    .replace(/提醒我|截止|到期|^\s*[，,]/g, '')
    .replace(/\s+/g, ' ')
    .trim()

  return {
    title: cleanTitle || text.trim(),
    slot,
    repeat,
    priority,
    tags,
    remind,
    watch,
    dateLabel: formatSlotLabel(slot, dayOf(now)),
  }
}

export function newAction(executorKind: string, slot: AgendaSlot, workspaceId = ''): AgendaAction {
  const relative = Boolean(slot.start || slot.due)
  return {
    id: '', revision: 0, nextPosition: -1, name: executorKind === 'reminder' ? t('提醒我') : '',
    enabled: true, executorKind, workspaceId, scheduleKind: relative ? 'relative' : executorKind === 'reminder' ? 'once' : 'cron',
    timezone: localZone, anchor: slot.start || !slot.due ? 'start' : 'due', offsetMinutes: relative ? 0 : undefined,
    intervalSec: 3600, cronExpr: '0 9 * * *', misfirePolicy: 'run_once', concurrencyPolicy: 'forbid',
    timeoutSec: 600, payload: executorKind === 'agent_turn' ? { prompt: '', sessionMode: 'new_thread' } : {},
  }
}

export function newItem(seed: ScheduleSeed = {}, now = new Date()): AgendaItem {
  const text = seed.text?.trim() || ''
  const parsed = parsePlan(text, now)
  const slot = seed.due ? { due: seed.due } : parsed?.slot || {}
  const title = (parsed?.title || text).split('\n')[0].slice(0, 120)
  const watch = /持续关注|帮我盯|每天检查|持续跟进/.test(text) && seed.source?.kind === 'thread'
  const item: AgendaItem = {
    id: '', title, description: title === text ? '' : text, priority: parsed?.priority || 0,
    tags: parsed?.tags?.length ? [...parsed.tags] : [], version: 0, owner: watch ? 'assistant' : 'me',
    parentId: seed.parentId, source: seed.source, position: 0, done: false, updatedAt: now.toISOString(),
    schedule: { timezone: localZone, repeat: parsed?.repeat || '', every: 1, slot }, actions: [],
  }
  if (seed.source?.kind === 'learn' && (seed.source.ref.startsWith('goal/v1/') || seed.source.ref.startsWith('episode/v1/'))) {
    const reviewAt = seed.reviewAt ? new Date(seed.reviewAt) : now
    const tomorrow = shiftDay(now, 1)
    const start = reviewAt > tomorrow ? shiftDay(reviewAt, 0) : tomorrow
    start.setHours(19)
    if (start < reviewAt) start.setDate(start.getDate() + 1)
    item.schedule.slot = { start: localTime(start), end: localTime(new Date(start.getTime() + 300000)) }
    item.actions.push({ ...newAction('reminder', item.schedule.slot), misfirePolicy: 'skip', graceMinutes: 2 })
  } else if (watch) {
    item.schedule.slot = {}
    item.schedule.repeat = ''
    item.actions.push({ ...newAction('agent_turn', {}, seed.source?.workspaceId), watch: true, payload: { prompt: text, sessionMode: 'new_thread' } })
  } else if (parsed && /提醒我/.test(text)) item.actions.push(newAction('reminder', slot))
  return item
}

export function conflicts(entries: AgendaEntry[]) {
  const overlapping = new Set<AgendaEntry>()
  const sorted = entries.filter(entry => entry.end && !entry.status).sort((left, right) => left.at.localeCompare(right.at))
  let longest: AgendaEntry | undefined
  for (const entry of sorted) {
    if (longest?.end && entry.at < longest.end) {
      overlapping.add(longest)
      overlapping.add(entry)
    }
    if (!longest || entry.end! > longest.end!) longest = entry
  }
  return overlapping
}

export function suggestSlot(entries: AgendaEntry[], now: Date, duration = 30, deadline?: string) {
  const busy = entries.filter(entry => !entry.status && entry.end)
  for (let offset = 0; offset < 7; offset++) {
    const day = shiftDay(now, offset)
    for (let minute = 9 * 60; minute + duration <= 18 * 60; minute += 30) {
      const start = new Date(day)
      start.setMinutes(minute)
      if (start < now) continue
      const end = new Date(start.getTime() + duration * 60000)
      if (deadline && end > new Date(deadline)) return
      if (!busy.some(entry => start < new Date(entry.end!) && end > new Date(entry.at))) {
        return { start: localTime(start), end: localTime(end) }
      }
    }
  }
}

export function buildAISchedulePrompt(
  intent: AIScheduleIntent,
  opts: {
    todayKey: string
    timezone?: string
    selectedItem?: AgendaItem
    inboxItems?: AgendaItem[]
    todayItems?: AgendaItem[]
    conflictCount?: number
    freeText?: string
  },
): string {
  const tz = opts.timezone || localZone
  if (intent === 'organize_inbox') {
    const sample = (opts.inboxItems || []).slice(0, 12).map(it => `- ${it.title} (id:${it.id}, v:${it.version})`).join('\n')
    return [
      `请调用 agenda_list 查看我的收集箱未排期事项，帮我整理归类：补充合理优先级、简洁标签和建议执行日期，并直接通过 agenda_update 更新。时区 ${tz}，今天 ${opts.todayKey}。`,
      sample ? `当前收集箱预览：\n${sample}` : '',
    ].filter(Boolean).join('\n')
  }
  if (intent === 'time_block') {
    const sample = (opts.todayItems || []).slice(0, 12).map(it => {
      const time = it.schedule?.slot?.start || it.schedule?.slot?.due || '未定时'
      return `- ${it.title} [${time}] (id:${it.id}, v:${it.version})`
    }).join('\n')
    return [
      `请调用 agenda_list 结合我今天（${opts.todayKey}，时区 ${tz}）的已有日程${opts.conflictCount ? `（当前有 ${opts.conflictCount} 处时间冲突）` : ''}，为我编排今日清晰无冲突的时间块，必要时拆出缓冲空档，并通过 agenda_update 写入 start/end 时间。`,
      sample ? `当前今日与待排事项参考：\n${sample}` : '',
    ].filter(Boolean).join('\n')
  }
  if (intent === 'breakdown' && opts.selectedItem) {
    const it = opts.selectedItem
    return [
      `请将我的日程事项「${it.title}」（id:${it.id}，时区 ${tz}）拆解为 3 到 6 个清晰可执行的子事项，并直接调用 agenda_create（设置 parentId="${it.id}"）挂载到该事项下。`,
      it.description ? `事项说明：${it.description.slice(0, 300)}` : '',
    ].filter(Boolean).join('\n')
  }
  if (intent === 'create_watch') {
    const extra = opts.freeText?.trim()
    return extra
      ? `请帮我基于这条需求安排智能日程或持续关注任务（时区 ${tz}，今天 ${opts.todayKey}）：\n${extra}\n如需要周期定时检查变化或自动执行，请创建对应的日程/定时任务并告知我触发频率与关注要点。`
      : `我想新建一个由小明自动跟进或持续关注的智能日程（时区 ${tz}，今天 ${opts.todayKey}）。请先问清我要关注的对象与频率，再帮我创建。`
  }
  return opts.freeText?.trim() || `请帮我整理和规划今天的日程（${opts.todayKey}，时区 ${tz}）。`
}
