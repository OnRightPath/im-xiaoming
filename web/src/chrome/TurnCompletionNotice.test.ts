// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import TurnCompletionNotice from './TurnCompletionNotice.vue'

describe('TurnCompletionNotice', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows a completion notice for a new finished turn and replaces it on the next turn', async () => {
    setActivePinia(createPinia())
    const wrapper = mount(TurnCompletionNotice, {
      props: { signal: null, threadTitle: '修复通知' },
    })

    await wrapper.setProps({
      signal: { seq: 8, threadId: 'th-1', workspaceId: 'ws-1', status: 'done' },
    })
    expect(wrapper.get('[role="status"]').text()).toContain('小明已完成工作')
    expect(wrapper.get('[role="status"]').text()).toContain('修复通知')

    await wrapper.setProps({
      signal: { seq: 9, threadId: 'th-1', workspaceId: 'ws-1', status: 'failed' },
    })
    expect(wrapper.get('[role="status"]').text()).toContain('小明未能完成工作')
    wrapper.unmount()
  })

  it('does not present a completion notice for a turn paused for user input', async () => {
    setActivePinia(createPinia())
    const wrapper = mount(TurnCompletionNotice, { props: { signal: null } })
    await wrapper.setProps({
      signal: { seq: 10, threadId: 'th-1', workspaceId: 'ws-1', status: 'paused' },
    })
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
