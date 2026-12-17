// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SettingsAgentsPane from './SettingsAgentsPane.vue'

const { apiGet, apiPost, dispatchCommand } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  dispatchCommand: vi.fn(),
}))
vi.mock('@/kernel/protocol', () => ({ apiGet, apiPost, dispatchCommand }))

describe('SettingsAgentsPane & SettingsAgentAuth', () => {
  beforeEach(() => {
    apiGet.mockReset()
    apiPost.mockReset()
    dispatchCommand.mockReset()
  })

  it('starts device authorization for a signed-out Codex account', async () => {
    apiGet.mockResolvedValue({
      state: 'signedOut',
      supportsRelay: true,
      methods: [{ id: 'chatgptDeviceCode', name: 'ChatGPT 设备码', kind: 'deviceCode' }],
      relayProfiles: [],
    })
    apiPost.mockResolvedValue({
      flowId: 'login-flow',
      phase: 'waiting',
      interaction: {
        id: 'device',
        type: 'deviceCode',
        url: 'https://auth.openai.com/codex/device',
        userCode: 'ABCD-1234',
      },
    })
    const view = mount(SettingsAgentsPane, {
      props: {
        isAdmin: true,
        agents: [{ id: 'team-1', name: 'Codex team 1', backend: 'codex', enabled: true, authState: 'signedOut', canManageAuth: true }],
      },
    })
    await view.get('button[aria-label="登录 Codex team 1"]').trigger('click')
    await flushPromises()
    expect(apiGet).toHaveBeenCalledWith('/api/agent-auth/team-1')
    expect(view.text()).toContain('官方登录')
    expect(view.text()).toContain('用 ChatGPT 账号登录')
    expect(view.text()).toContain('中转站连接')
    await view.findAll('button').find((button) => button.text().includes('ChatGPT 设备码'))!.trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/agent-auth/team-1/start', { methodId: 'chatgptDeviceCode' })
    expect(view.get('code').text()).toBe('ABCD-1234')
    expect(view.get('a').attributes('href')).toBe('https://auth.openai.com/codex/device')
    view.unmount()
  })

  it('does not show Login prompt for connected or relay-configured agents and supports switching relays', async () => {
    const relays = [
      { id: 'relay-a', name: 'Primary Relay', baseUrl: 'https://relay.example.com/v1', keyMask: 'sk-7••••1db7', hasKey: true, provider: 'codex' },
      { id: 'relay-b', name: 'Relay B', baseUrl: 'https://relay-b.example/v1', keyMask: 'sk-b••••9999', hasKey: true, provider: 'codex' },
    ]
    apiGet.mockResolvedValue({
      state: 'configured',
      canLogout: true,
      supportsRelay: true,
      activeRelay: { profileId: 'relay-a', name: 'Primary Relay', baseUrl: 'https://relay.example.com/v1', hasKey: true },
      relayProfiles: relays,
      methods: [{ id: 'chatgptDeviceCode', name: 'ChatGPT 设备码', kind: 'deviceCode' }],
    })
    apiPost.mockResolvedValue({
      state: 'configured',
      canLogout: true,
      supportsRelay: true,
      activeRelay: { profileId: 'relay-b', name: 'Relay B', baseUrl: 'https://relay-b.example/v1', hasKey: true },
      relayProfiles: relays,
      methods: [{ id: 'chatgptDeviceCode', name: 'ChatGPT 设备码', kind: 'deviceCode' }],
    })

    const view = mount(SettingsAgentsPane, {
      props: {
        isAdmin: true,
        agents: [
          { id: 'codex', name: 'Codex', backend: 'codex', enabled: true, authState: 'connected', canManageAuth: true },
          { id: 'codex-relay', name: 'Codex Relay', backend: 'codex', enabled: true, adminOnly: true, authState: 'configured', authDetail: 'Primary Relay', canManageAuth: true },
        ],
      },
    })

    // Zero "登录" buttons anywhere on authenticated or relay-configured agents
    expect(view.findAll('.agent-login-button')).toHaveLength(0)
    expect(view.text()).not.toContain('登录')
    expect(view.text()).toContain('中转 · Primary Relay')

    // Open relay switcher for Codex Relay
    await view.get('button[aria-label="管理 Codex Relay 账号"]').trigger('click')
    await flushPromises()
    expect(view.text()).toContain('Primary Relay')
    expect(view.text()).toContain('当前使用')
    expect(view.text()).toContain('Relay B')

    // One-click switch to Relay B
    await view.findAll('button').find((b) => b.text().includes('切换使用'))!.trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/agent-auth/codex-relay/relay', { profileId: 'relay-b' })
    expect(view.emitted('authChanged')).toEqual([['codex-relay']])
    expect(view.text()).toContain('https://relay-b.example/v1')

    view.unmount()
  })

  it('hides all auth action buttons when user cannot manage credentials', () => {
    const view = mount(SettingsAgentsPane, {
      props: {
        isAdmin: false,
        agents: [
          { id: 'codex', name: 'Codex', backend: 'codex', enabled: true, authState: 'connected', canManageAuth: false },
          { id: 'kimi', name: 'Kimi', backend: 'kimi', enabled: true, authState: 'signedOut', canManageAuth: false },
        ],
      },
    })
    expect(view.findAll('button')).toHaveLength(0)
    view.unmount()
  })
})
