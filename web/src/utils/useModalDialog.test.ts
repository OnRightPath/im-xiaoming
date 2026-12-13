// @vitest-environment jsdom
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { installNativeBridge } from './nativeBridge'
import { useModalDialog } from './useModalDialog'

describe('useModalDialog', () => {
  it('traps Tab focus, handles Escape/native back, and restores trigger focus on unmount', async () => {
    installNativeBridge()
    const trigger = document.createElement('button')
    trigger.textContent = 'Open'
    document.body.appendChild(trigger)
    trigger.focus()
    expect(document.activeElement).toBe(trigger)

    const onDismiss = vi.fn(() => true)
    const TestModal = defineComponent({
      setup() {
        const el = ref<HTMLElement | null>(null)
        useModalDialog({ containerRef: el, onDismiss })
        return () =>
          h('div', { ref: el, tabindex: -1 }, [
            h('button', { id: 'btn-first' }, 'First'),
            h('button', { id: 'btn-last' }, 'Last'),
          ])
      },
    })

    const wrapper = mount(TestModal, { attachTo: document.body })
    await nextTick()

    const first = document.getElementById('btn-first') as HTMLButtonElement
    const last = document.getElementById('btn-last') as HTMLButtonElement
    expect(document.activeElement).toBe(first)

    // Tab at last wraps to first
    last.focus()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(first)

    // Shift+Tab at first wraps to last
    document.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }),
    )
    expect(document.activeElement).toBe(last)

    // Escape invokes onDismiss
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    expect(onDismiss).toHaveBeenCalledTimes(1)

    // Native Back invokes registered overlay closer
    expect(window.__cbNativeBridge?.closeTopOverlay()).toBe('handled')
    expect(onDismiss).toHaveBeenCalledTimes(2)

    wrapper.unmount()
    expect(document.activeElement).toBe(trigger)
    trigger.remove()
  })
})
