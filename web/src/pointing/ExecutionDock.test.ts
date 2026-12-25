// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import ExecutionDock from './ExecutionDock.vue'

describe('ExecutionDock', () => {
  it('stays completely hidden when there are no anchors or inline diff, even while running', () => {
    const wrapper = mount(ExecutionDock, {
      props: {
        anchors: [],
        openCount: 0,
        resolvedCount: 0,
        focusedId: '',
        pendingIds: [],
        running: true,
        hasInlineDiff: false,
        showInlineDiff: false,
      },
    })
    expect(wrapper.find('.exec-dock-shell').exists()).toBe(false)
    wrapper.unmount()
  })

  it('renders only red-pen controls without a pulse strip or duplicate dialogue button when anchors exist', () => {
    const wrapper = mount(ExecutionDock, {
      props: {
        anchors: [
          {
            id: 'a1',
            artifactId: 'file:README.md',
            kind: 'annotation',
            status: 'open',
            intent: 'edit',
            quote: 'hello',
            note: '精简这句',
            messages: [],
            updatedAt: '',
          },
        ],
        openCount: 1,
        resolvedCount: 0,
        focusedId: '',
        pendingIds: ['a1'],
        running: true,
        hasInlineDiff: false,
        showInlineDiff: false,
      },
    })

    expect(wrapper.find('.exec-dock').exists()).toBe(true)
    expect(wrapper.find('.pulse-strip').exists()).toBe(false)
    expect(wrapper.find('button[title="展开/收起对话副驾"]').exists()).toBe(false)
    expect(wrapper.find('.pin-dot.pulsing').exists()).toBe(true)
    expect((wrapper.find('.dock-act.primary').element as HTMLButtonElement).disabled).toBe(true)
    wrapper.unmount()
  })

  it('keeps review actions available until the last outstanding change is accepted', async () => {
    const wrapper = mount(ExecutionDock, {
      props: {
        anchors: [{
          id: 'a1', artifactId: 'file:demo.md', kind: 'annotation', status: 'resolved',
          quote: 'hello', messages: [], updatedAt: '',
        }],
        openCount: 0, resolvedCount: 1, focusedId: '', pendingIds: [],
        running: false, hasInlineDiff: true, showInlineDiff: false,
      },
    })
    try {
      await wrapper.get('.dock-act.ok').trigger('click')
      expect(wrapper.emitted('acceptAll')).toHaveLength(1)
      expect(wrapper.find('.exec-dock').exists()).toBe(true)
      await wrapper.setProps({ anchors: [], resolvedCount: 0, hasInlineDiff: false })
      expect(wrapper.find('.exec-dock-shell').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('hides write actions (apply, accept, rollback) in readOnly mode while keeping diff toggle and pin inspection', () => {
    const wrapper = mount(ExecutionDock, {
      props: {
        anchors: [
          {
            id: 'a1',
            artifactId: 'file:demo.md',
            kind: 'annotation',
            status: 'open',
            quote: 'hello',
            messages: [],
            updatedAt: '',
          },
          {
            id: 'a2',
            artifactId: 'file:demo.md',
            kind: 'annotation',
            status: 'resolved',
            quote: 'world',
            messages: [],
            updatedAt: '',
          },
        ],
        openCount: 1,
        resolvedCount: 1,
        focusedId: '',
        pendingIds: [],
        running: false,
        hasInlineDiff: true,
        showInlineDiff: false,
        readOnly: true,
      },
    })
    try {
      expect(wrapper.findAll('.pin-dot')).toHaveLength(2)
      expect(wrapper.find('.dock-icon-btn').exists()).toBe(true)
      expect(wrapper.find('.dock-icon-btn.warn').exists()).toBe(false)
      expect(wrapper.find('.dock-act.primary').exists()).toBe(false)
      expect(wrapper.find('.dock-act.ok').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
