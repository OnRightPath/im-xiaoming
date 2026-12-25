// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import SymbolActionBar from './SymbolActionBar.vue'
import type { PointPick } from './types'

const samplePick: PointPick = {
  target: { kind: 'text', file: 'guide.md', line: 3, quote: 'hello world' },
  rect: { x: 240, y: 200, bottom: 224 },
  canDirectDelete: true,
  symbolActions: [
    { id: 'shrink', glyph: 'shrink', tooltip: '精简', intent: 'edit', prompt: '精简这段' },
  ],
}

describe('SymbolActionBar read-only guards', () => {
  it('shows full edit, delete, proofread, whiteboard, and scratch tools when writable', () => {
    const wrapper = mount(SymbolActionBar, {
      props: { pick: samplePick, readOnly: false },
      global: { stubs: { teleport: true } },
    })
    try {
      expect(wrapper.find('[aria-label="标删"]').exists()).toBe(true)
      expect(wrapper.find('[aria-label="直删"]').exists()).toBe(true)
      expect(wrapper.find('[aria-label="精简"]').exists()).toBe(true)
      expect(wrapper.find('[aria-label="批注"]').exists()).toBe(true)
      expect(wrapper.find('[aria-label="白板讲解"]').exists()).toBe(true)
      expect(wrapper.find('[aria-label="存入随记"]').exists()).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })

  it('hides all mutating edit/delete/proofread actions in readOnly mode while preserving whiteboard and scratch', async () => {
    vi.useFakeTimers()
    try {
      const wrapper = mount(SymbolActionBar, {
        props: { pick: samplePick, readOnly: true },
        global: { stubs: { teleport: true } },
      })
      try {
        expect(wrapper.find('[aria-label="标删"]').exists()).toBe(false)
        expect(wrapper.find('[aria-label="直删"]').exists()).toBe(false)
        expect(wrapper.find('[aria-label="精简"]').exists()).toBe(false)
        expect(wrapper.find('[aria-label="批注"]').exists()).toBe(false)
        expect(wrapper.find('[aria-label="白板讲解"]').exists()).toBe(true)
        expect(wrapper.find('[aria-label="存入随记"]').exists()).toBe(true)

        vi.advanceTimersByTime(400)
        await wrapper.get('[aria-label="白板讲解"]').trigger('click')
        await wrapper.get('[aria-label="存入随记"]').trigger('click')
        expect(wrapper.emitted('sendWhiteboard')).toHaveLength(1)
        expect(wrapper.emitted('saveScratch')).toHaveLength(1)
        expect(wrapper.emitted('commit')).toBeUndefined()
        expect(wrapper.emitted('directDelete')).toBeUndefined()
      } finally {
        wrapper.unmount()
      }
    } finally {
      vi.useRealTimers()
    }
  })
})
