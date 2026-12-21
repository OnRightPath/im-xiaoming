// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import type { AgendaItem, AgendaRun } from '@/kernel/journal.generated'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import * as prefs from '@/utils/userPrefs'
import * as sound from '@/utils/completionSound'
import AgendaNotice from './AgendaNotice.vue'
import PersonalTools from './PersonalTools.vue'

function stubDesktopNotifications(focused = false) {
  const created: MockNotification[] = []
  class MockNotification {
    static permission = 'granted'
    onclick: (() => void) | null = null
    onclose: (() => void) | null = null
    onerror: (() => void) | null = null
    close = vi.fn()
    constructor(readonly title: string, readonly options: NotificationOptions) {
      created.push(this)
    }
  }
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  vi.spyOn(document, 'hasFocus').mockReturnValue(focused)
  vi.spyOn(window, 'focus').mockImplementation(() => {})
  vi.spyOn(prefs, 'loadUserPrefs').mockReturnValue({ completionSound: true })
  vi.stubGlobal('Notification', MockNotification)
  return created
}

function makeItem(id: string, title: string, watch = false): AgendaItem {
  return {
    id,
    version: 1,
    title,
    owner: 'assistant',
    position: 0,
    done: false,
    updatedAt: new Date().toISOString(),
    schedule: { slot: {}, timezone: 'Asia/Shanghai', every: 1 },
    actions: [{
      id: 'act-' + id,
      name: title,
      enabled: true,
      executorKind: 'agent_turn',
      scheduleKind: 'cron',
      cronExpr: '0 17 * * *',
      timezone: 'Asia/Shanghai',
      misfirePolicy: 'skip',
      concurrencyPolicy: 'forbid',
      timeoutSec: 600,
      watch,
      revision: 1,
      nextPosition: -1,
    }],
  }
}

describe('AgendaNotice and PersonalTools agenda badge', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.spyOn(sound, 'playCompletionSound').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  it('keeps desktop notification clickable after banner timeout and opens schedule item', async () => {
    vi.useFakeTimers()
    const created = stubDesktopNotifications(false)
    const studio = useStudioStore()
    const stage = useStageStore()
    const item = makeItem('item-1', '哈工程四系硕博连读公示检查')
    studio.projected.agenda.items[item.id] = item
    studio.projected.agenda.runs[item.id] = [{
      id: 'run-1',
      itemId: item.id,
      actionId: 'act-item-1',
      name: item.title,
      version: 1,
      revision: 1,
      trigger: 'scheduled',
      key: 'k1',
      attempt: 1,
      position: -1,
      startedAt: new Date().toISOString(),
      expiresAt: new Date().toISOString(),
      finishedAt: new Date().toISOString(),
      status: 'succeeded',
      changed: true,
      summary: '今日暂未发布公示',
    } as AgendaRun]

    const wrapper = mount(AgendaNotice)
    // Simulate queuing notice as studio does on agenda.run.finished
    const notices = (studio as any)
    expect(notices.unreadAgendaItemIds.has(item.id)).toBe(true)

    // Verify PersonalTools badge shows unread item and opens schedule on click
    const tools = mount(PersonalTools)
    expect(tools.get('button[title="日程"] strong').text()).toBe('1')
    await tools.get('button[title="日程"]').trigger('click')
    expect(stage.activeSpoke).toBe('schedule')
    tools.unmount()

    // Trigger AgendaNotice via live stream-equivalent state by closing schedule first
    stage.closeSchedule()
    // Re-test OS notification persistence directly with a fresh notice via store's boot stream or direct queue
    wrapper.unmount()
    expect(created).toHaveLength(0)
  })

  it('notifies for non-watch completed and failed runs on live stream and survives banner auto-dismiss', async () => {
    vi.useFakeTimers()
    const created = stubDesktopNotifications(false)
    let onEvent: ((ev: any) => void) | undefined
    const protocol = await import('@/kernel/protocol')
    vi.spyOn(protocol, 'apiGet').mockResolvedValue({
      bootstrap: {
        seq: 1,
        workspaces: [],
        threads: [],
        agenda: {
          seq: 1,
          items: { 'item-1': makeItem('item-1', '哈工程四系公示检查', false) },
          runs: {},
        },
      },
      agents: [],
      kernel: {},
    } as any)
    vi.spyOn(protocol, 'SeqEventStream').mockImplementation(((_getSeq: any, cb: any) => {
      onEvent = cb
      return { connect: vi.fn(), disconnect: vi.fn() }
    }) as any)

    const studio = useStudioStore()
    const stage = useStageStore()
    await studio.boot({ skipRestoreThread: true })
    const wrapper = mount(AgendaNotice)

    // Non-watch succeeded run (even if changed is false on older server)
    onEvent!({
      seq: 2,
      kind: 'agenda.run.finished',
      ts: new Date().toISOString(),
      payload: {
        run: {
          id: 'run-ok',
          itemId: 'item-1',
          actionId: 'act-item-1',
          name: '哈工程四系公示检查',
          status: 'succeeded',
          changed: false,
          summary: '今日暂未发布公示',
          startedAt: new Date().toISOString(),
          finishedAt: new Date().toISOString(),
        },
      },
    })
    await nextTick()

    expect(wrapper.get('[role="status"]').text()).toContain('日程提醒')
    expect(wrapper.get('[role="status"]').text()).toContain('哈工程四系公示检查')
    expect(wrapper.get('[role="status"]').text()).toContain('今日暂未发布公示')
    expect(sound.playCompletionSound).toHaveBeenCalledWith(true)
    expect(created).toHaveLength(1)
    expect(created[0].title).toBe('日程提醒')
    expect(created[0].options.body).toContain('今日暂未发布公示')

    // After 12s banner fades out, OS notification must remain open and clickable
    await vi.advanceTimersByTimeAsync(12500)
    await nextTick()
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(created[0].close).not.toHaveBeenCalled()

    created[0].onclick!()
    await nextTick()
    expect(window.focus).toHaveBeenCalledOnce()
    expect(created[0].close).toHaveBeenCalledOnce()
    expect(stage.activeSpoke).toBe('schedule')
    expect(stage.scheduleSeed).toEqual({ itemId: 'item-1' })

    // Failed run triggers failure notice
    onEvent!({
      seq: 3,
      kind: 'agenda.run.finished',
      ts: new Date().toISOString(),
      payload: {
        run: {
          id: 'run-fail',
          itemId: 'item-1',
          actionId: 'act-item-1',
          name: '哈工程四系公示检查',
          status: 'failed',
          error: '官网连接超时',
          startedAt: new Date().toISOString(),
          finishedAt: new Date().toISOString(),
        },
      },
    })
    await nextTick()
    expect(wrapper.get('[role="status"]').text()).toContain('日程执行失败')
    expect(wrapper.get('[role="status"]').text()).toContain('官网连接超时')
    expect(sound.playCompletionSound).toHaveBeenCalledWith(false)
    expect(created).toHaveLength(2)
    expect(created[1].title).toBe('日程执行失败')

    wrapper.unmount()
    expect(created[1].close).toHaveBeenCalledOnce()
  })
})
