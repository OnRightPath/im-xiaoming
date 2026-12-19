// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import TerminalSurface from './TerminalSurface.vue'

const focus = vi.fn()
const writeln = vi.fn()
vi.mock('@/stores/studio', () => ({ useStudioStore: () => ({ activeWorkspace: { id: 'test' } }) }))
vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    focus = focus
    writeln = writeln
    open() {}
    loadAddon() {}
    onData() {}
    dispose() {}
  },
}))
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit() {} } }))

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('retries failed handshakes, focuses on open and respects shell exit', async () => {
  vi.useFakeTimers()
  const sockets: WebSocket[] = []
  vi.stubGlobal('WebSocket', class {
    constructor() { sockets.push(this as unknown as WebSocket) }
    close() {}
    send() {}
  })
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  const wrapper = mount(TerminalSurface)
  try {
    for (let i = 0; i < 3; i++) {
      sockets[i].onclose!(new CloseEvent('close'))
      vi.runAllTimers()
    }
    expect(sockets).toHaveLength(3)
    expect(writeln).toHaveBeenCalledOnce()
    await wrapper.get('button').trigger('click')
    sockets[3].onopen!(new Event('open'))
    expect(focus).toHaveBeenCalledOnce()
    sockets[3].onclose!(new CloseEvent('close'))
    vi.runAllTimers()
    expect(sockets).toHaveLength(4)
  } finally {
    wrapper.unmount()
  }
})
