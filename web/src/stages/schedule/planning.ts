import type { AgendaAction, AgendaEntry, AgendaItem, AgendaSlot } from '@/kernel/journal.generated'
import type { ScheduleSeed } from '@/stores/stageStore'
import { t } from '@/i18n'

export const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

export function localTime(date: Date) {
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}

export function dayOf(date: Date) {
  return localTime(date).slice(0, 10)
}

export function shiftDay(date: Date, days: number) {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate() + days)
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

export function parsePlan(text: string, now = new Date()) {
  const day = text.match(/今天|明天|后天|每天|每周[一二三四五六日天]|(?:下|本)?周[一二三四五六日天]|\d{4}-\d{2}-\d{2}|\d{1,2}月\d{1,2}日|\btoday\b|\btomorrow\b/i)?.[0]
  const clock = text.match(/(上午|下午|中午|晚上|早上)?\s*(\d{1,2}|[一二两三四五六七八九十]{1,2})(?:[:：]([0-5]\d)|点(半|[0-5]?\d分?)?)/)
  if (!day && !clock) return
  let date = shiftDay(now, 0)
  if (day === '明天' || day?.toLowerCase() === 'tomorrow') date = shiftDay(now, 1)
  else if (day === '后天') date = shiftDay(now, 2)
  else if (day?.includes('周')) {
    const weekday = '一二三四五六日天'.indexOf(day.slice(-1))
    const diff = Math.min(weekday, 6) - (now.getDay() + 6) % 7
    date = shiftDay(now, diff + (day.startsWith('下') || (!day.startsWith('本') && diff < 0) ? 7 : 0))
  } else if (day?.includes('月')) {
    const [month, number] = day.split(/[月日]/).map(Number)
    date = new Date(now.getFullYear(), month - 1, number)
    if (date.getMonth() !== month - 1 || date.getDate() !== number) return
  } else if (day?.includes('-')) {
    date = new Date(day + 'T00:00')
    if (!Number.isFinite(date.getTime()) || dayOf(date) !== day) return
  }
  let when = dayOf(date)
  if (clock) {
    const digits = '零一二三四五六七八九'
    const raw = clock[2].replace('两', '二')
    let hour = Number(raw)
    if (!Number.isFinite(hour)) hour = raw.startsWith('十') ? 10 + (raw.length === 1 ? 0 : digits.indexOf(raw[1])) : digits.indexOf(raw)
    if (hour < 0 || hour > 23) return
    if (clock[1] && /下午|中午|晚上/.test(clock[1]) && hour < 12) hour += 12
    const minutes = clock[3] || (clock[4] === '半' ? '30' : clock[4]?.replace('分', '') || '00')
    when += 'T' + String(hour).padStart(2, '0') + ':' + minutes.padStart(2, '0')
  }
  const title = text.replace(day || '', '').replace(clock?.[0] || '', '').replace(/提醒我|截止|^\s*[，,]/g, '').trim()
  return {
    title: title || text,
    slot: /截止|到期/.test(text) ? { due: when } : { start: when },
    repeat: day === '每天' ? 'daily' : day?.startsWith('每周') ? 'weekly' : '',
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
    id: '', title, description: title === text ? '' : text, version: 0, owner: watch ? 'assistant' : 'me',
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
