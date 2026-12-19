// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import * as prefs from '@/utils/userPrefs'
import TurnCompletionNotice from './TurnCompletionNotice.vue'

function mockSystemNotifications() {
  const notifications: MockNotification[] = []
  class MockNotification {
    static permission = 'granted'
    onclick: (() => void) | null = null
    close = vi.fn()
    constructor(_title: string, readonly options: NotificationOptions) {
      notifications.push(this)
    }
  }
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
  vi.spyOn(window, 'focus').mockImplementation(() => {})
  vi.spyOn(prefs, 'loadUserPrefs').mockReturnValue({ completionNotifications: true, completionSound: false })
  vi.stubGlobal('Notification', MockNotification)
  return notifications
}

describe('TurnCompletionNotice', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  it('shows a completion notice for a new finished turn and replaces it on the next turn', async () => {
    const wrapper = mount(TurnCompletionNotice, {
      props: { signal: null, threadTitle: '修复通知' },
    })

    await wrapper.setProps({
      signal: { seq: 8, threadId: 'th-1', workspaceId: 'ws-1', status: 'done' },
    })
    expect(wrapper.get('[role="status"]').text()).toContain('小明已完成工作')
    expect(wrapper.get('[role="status"]').text()).toContain('修复通知')

    await wrapper.setProps({
      signal: { seq: 9, threadId: 'th-2', workspaceId: 'ws-2', status: 'failed' },
      threadTitle: '第二个对话',
    })
    expect(wrapper.get('[role="status"]').text()).toContain('小明未能完成工作')
    await wrapper.get('button[title="查看对话"]').trigger('click')
    expect(wrapper.emitted('openThread')).toEqual([['th-2']])
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('does not present a completion notice for a turn paused for user input', async () => {
    const wrapper = mount(TurnCompletionNotice, { props: { signal: null } })
    await wrapper.setProps({
      signal: { seq: 10, threadId: 'th-1', workspaceId: 'ws-1', status: 'paused' },
    })
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps the visible title and click target together when another thread pauses', async () => {
    const wrapper = mount(TurnCompletionNotice, { props: { signal: null } })
    await wrapper.setProps({
      signal: { seq: 1, threadId: 'a', workspaceId: 'ws-1', status: 'done' },
      threadTitle: '已完成的对话',
    })
    await wrapper.setProps({
      signal: { seq: 2, threadId: 'b', workspaceId: 'ws-2', status: 'paused' },
      threadTitle: '等待输入的对话',
    })
    expect(wrapper.get('.turn-notice-thread').text()).toBe('已完成的对话')
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('openThread')).toEqual([['a']])
    wrapper.unmount()
  })

  it('opens each system notification independently and only dismisses its own banner', async () => {
    const notifications = mockSystemNotifications()
    const wrapper = mount(TurnCompletionNotice, { props: { signal: null } })
    for (const id of [1, 2]) {
      await wrapper.setProps({
        signal: { seq: id, threadId: 'th-' + id, workspaceId: 'ws-' + id, status: 'done' },
        threadTitle: '对话 ' + id,
      })
    }
    expect(notifications).toHaveLength(2)
    const [first, second] = notifications
    expect(first.options.body).toContain('对话 1')
    first.onclick!()
    await nextTick()
    expect(window.focus).toHaveBeenCalledOnce()
    expect(first.close).toHaveBeenCalledOnce()
    expect(second.close).not.toHaveBeenCalled()
    expect(wrapper.emitted('openThread')).toEqual([['th-1']])
    expect(wrapper.get('.turn-notice-thread').text()).toBe('对话 2')
    await wrapper.get('button').trigger('click')
    expect(second.close).toHaveBeenCalledOnce()
    expect(wrapper.emitted('openThread')).toEqual([['th-1'], ['th-2']])
    wrapper.unmount()
  })

  it('keeps system clicks working after timeout but retires them on session teardown', async () => {
    vi.useFakeTimers()
    const notifications = mockSystemNotifications()
    const wrapper = mount(TurnCompletionNotice, { props: { signal: null } })
    await wrapper.setProps({ signal: { seq: 1, threadId: 'a', workspaceId: 'ws', status: 'done' } })
    await vi.advanceTimersByTimeAsync(5300)
    expect(wrapper.find('button').exists()).toBe(false)
    notifications[0].onclick!()
    expect(wrapper.emitted('openThread')).toEqual([['a']])
    await wrapper.setProps({ signal: { seq: 2, threadId: 'b', workspaceId: 'ws', status: 'done' } })
    wrapper.unmount()
    expect(notifications[1].onclick).toBeNull()
    expect(notifications[1].close).toHaveBeenCalledOnce()
  })
})
