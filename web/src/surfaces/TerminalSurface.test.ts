// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import TerminalSurface from './TerminalSurface.vue'

const focus = vi.fn()
const writeln = vi.fn()
const mockStudio = reactive<{
  activeWorkspace: { id: string; path?: string; name?: string } | null
  canOpenTerminal?: boolean
  activeOwnerUserId?: number
  activeWorkspaceOwnerUserId?: number
}>({
  activeWorkspace: { id: 'test' },
  canOpenTerminal: true,
  activeOwnerUserId: undefined,
  activeWorkspaceOwnerUserId: undefined,
})

vi.mock('@/stores/studio', () => ({ useStudioStore: () => mockStudio }))
vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    focus = focus
    writeln = writeln
    reset() {}
    open() {}
    loadAddon() {}
    onData() {}
    dispose() {}
  },
}))
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit() {} } }))

beforeEach(() => {
  focus.mockReset()
  writeln.mockReset()
  mockStudio.activeWorkspace = { id: 'test' }
  mockStudio.canOpenTerminal = true
  mockStudio.activeOwnerUserId = undefined
  mockStudio.activeWorkspaceOwnerUserId = undefined
})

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

it('refuses /api/pty connection and shows calm read-only empty state when canOpenTerminal is false', () => {
  mockStudio.canOpenTerminal = false
  const urls: string[] = []
  vi.stubGlobal('WebSocket', class {
    constructor(url: string) { urls.push(url) }
    close() {}
    send() {}
  })
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  const wrapper = mount(TerminalSurface)
  try {
    expect(urls).toHaveLength(0)
    expect(wrapper.find('.term-shell').exists()).toBe(false)
    expect(wrapper.get('.term-readonly-card').text()).toContain('仅查看权限不支持打开终端')
  } finally {
    wrapper.unmount()
  }
})

it('forwards ownerUserId on /api/pty WebSocket URL for shared collaborative workspaces', () => {
  mockStudio.activeWorkspace = { id: 'ws-proj', name: 'Family Project' }
  mockStudio.activeWorkspaceOwnerUserId = 42
  mockStudio.canOpenTerminal = true
  const urls: string[] = []
  vi.stubGlobal('WebSocket', class {
    constructor(url: string) { urls.push(url) }
    close() {}
    send() {}
  })
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  const wrapper = mount(TerminalSurface)
  try {
    expect(urls).toHaveLength(1)
    expect(urls[0]).toContain('/api/pty?workspaceId=ws-proj&ownerUserId=42')
  } finally {
    wrapper.unmount()
  }
})
