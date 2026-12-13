// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import type { Agent } from '@/kernel/types'
import SettingsAgentsPane from './SettingsAgentsPane.vue'

function makeAgents(): Agent[] {
  return [
    { id: 'antigravity', name: 'Antigravity', backend: 'antigravity', command: '/bin/agy', enabled: true },
    { id: 'codex', name: 'Codex', backend: 'codex', command: '/bin/codex', enabled: true },
    { id: 'codex-relay', name: 'Codex Relay', backend: 'codex', command: '/bin/codex', enabled: true, adminOnly: true },
  ]
}

function mockRowRects(wrapper: ReturnType<typeof mount>, rowHeight = 60, topStart = 100) {
  const rows = wrapper.findAll('.set-row')
  rows.forEach((row, idx) => {
    const el = row.element as HTMLElement
    vi.spyOn(el, 'getBoundingClientRect').mockImplementation(() => {
      const currentRows = Array.from(wrapper.element.querySelectorAll('.set-row'))
      const currentIdx = currentRows.indexOf(el)
      const top = topStart + (currentIdx >= 0 ? currentIdx : idx) * rowHeight
      return {
        top,
        bottom: top + rowHeight,
        left: 0,
        right: 400,
        width: 400,
        height: rowHeight,
        x: 0,
        y: top,
        toJSON: () => ({}),
      } as DOMRect
    })
  })
}

function dispatchPointer(target: EventTarget, type: string, init: Record<string, any>) {
  const evt = new Event(type, { bubbles: true, cancelable: true }) as any
  Object.assign(evt, { button: 0, pointerId: 1, pointerType: 'mouse', isPrimary: true, clientX: 20, clientY: 0 }, init)
  target.dispatchEvent(evt)
}

describe('SettingsAgentsPane drag-and-drop sorting', () => {
  it('reorders agents by dragging the grip handle across rows', async () => {
    const wrapper = mount(SettingsAgentsPane, {
      props: { agents: makeAgents(), isAdmin: true },
      attachTo: document.body,
    })
    mockRowRects(wrapper)

    const handles = wrapper.findAll('.agent-drag-handle')
    expect(handles).toHaveLength(3)

    // Grab the 3rd row ("codex-relay", top=220..280) and drag above the 1st row's midpoint (130)
    dispatchPointer(handles[2].element, 'pointerdown', { clientY: 250 })
    dispatchPointer(window, 'pointermove', { clientY: 240 })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.set-row.is-dragging').attributes('data-agent-id')).toBe('codex-relay')

    dispatchPointer(window, 'pointermove', { clientY: 115 })
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('.set-row').map((r) => r.attributes('data-agent-id'))).toEqual([
      'codex-relay',
      'antigravity',
      'codex',
    ])

    dispatchPointer(window, 'pointerup', { clientY: 115 })
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('reorder')).toEqual([[['codex-relay', 'antigravity', 'codex']]])

    wrapper.unmount()
  })

  it('cancels drag on Escape without emitting reorder', async () => {
    const wrapper = mount(SettingsAgentsPane, {
      props: { agents: makeAgents(), isAdmin: true },
      attachTo: document.body,
    })
    mockRowRects(wrapper)

    const handles = wrapper.findAll('.agent-drag-handle')
    dispatchPointer(handles[2].element, 'pointerdown', { clientY: 250 })
    dispatchPointer(window, 'pointermove', { clientY: 115 })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.set-row.is-dragging').exists()).toBe(true)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.set-row.is-dragging').exists()).toBe(false)
    expect(wrapper.emitted('reorder')).toBeFalsy()
    expect(wrapper.findAll('.set-row').map((r) => r.attributes('data-agent-id'))).toEqual([
      'antigravity',
      'codex',
      'codex-relay',
    ])

    wrapper.unmount()
  })

  it('supports keyboard ArrowUp/ArrowDown sorting and hides drag handles for non-admins', async () => {
    const adminWrap = mount(SettingsAgentsPane, {
      props: { agents: makeAgents(), isAdmin: true },
    })
    const handles = adminWrap.findAll('.agent-drag-handle')
    await handles[2].trigger('keydown', { key: 'ArrowUp' })
    expect(adminWrap.emitted('reorder')).toEqual([[['antigravity', 'codex-relay', 'codex']]])
    adminWrap.unmount()

    const userWrap = mount(SettingsAgentsPane, {
      props: { agents: makeAgents(), isAdmin: false },
    })
    expect(userWrap.findAll('.agent-drag-handle')).toHaveLength(0)
    expect(userWrap.find('.set-row.can-drag').exists()).toBe(false)
    userWrap.unmount()
  })
})
