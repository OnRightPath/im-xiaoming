// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Agent, ProviderTemplate } from '@/kernel/types'
import SettingsAgentDrawer from './SettingsAgentDrawer.vue'
import SettingsAgentsPane from './SettingsAgentsPane.vue'
import SettingsUsersPane from './SettingsUsersPane.vue'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: any[]) => apiGetMock(...args),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
}))

describe('ACP agent management UI suite', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    apiGetMock.mockReset()
    dispatchCommandMock.mockReset()
    apiGetMock.mockResolvedValue({ groups: [] })
  })

  it('SettingsAgentDrawer edits args, incremental envSet/envUnset, specialty, systemPrompt and tests connection', async () => {
    const templates: ProviderTemplate[] = [
      {
        id: 'kimi',
        name: 'Kimi Code',
        icon: 'kimi',
        specialty: 'Kimi 长上下文',
        defaultCommand: 'kimi',
        defaultArgs: ['acp'],
        defaultEffort: 'on',
      },
    ]
    const existing: Agent = {
      id: 'my-kimi',
      name: 'My Kimi',
      backend: 'kimi',
      command: '/usr/local/bin/kimi',
      args: ['acp'],
      envKeys: ['OLD_KEY', 'KEEP_KEY'],
      specialty: '代码审查',
      defaultModel: '',
      defaultEffort: 'on',
      systemPrompt: 'Initial prompt',
      enabled: true,
      adminOnly: false,
    }

    dispatchCommandMock.mockResolvedValueOnce({
      result: {
        ok: true,
        commandFound: true,
        resolvedCommand: '/usr/local/bin/kimi',
        reachable: true,
        latencyMs: 42,
        protocolVersion: 1,
        supportsLoadSession: true,
        models: [
          { value: 'kimi-k3', name: 'Kimi K3' },
          { value: 'kimi-k2.5', name: 'Kimi K2.5' },
        ],
      },
    })

    const wrapper = mount(SettingsAgentDrawer, {
      props: { agent: existing, templates },
    })

    // Add an extra launch arg
    const argInput = wrapper.find('.arg-add-row input')
    await argInput.setValue('--verbose --timeout 30')
    await argInput.trigger('keydown.enter')
    expect(wrapper.findAll('.arg-chip')).toHaveLength(4)

    // Mark OLD_KEY for deletion
    const delKeyBtns = wrapper.findAll('.env-existing-chip .env-chip-act.danger')
    await delKeyBtns[0].trigger('click')
    expect(wrapper.findAll('.env-existing-chip')[0].classes()).toContain('removing')

    // Add a new write-only env entry
    const addEnvBtn = wrapper.find('.env-head-row button')
    await addEnvBtn.trigger('click')
    await wrapper.find('.env-key-input').setValue('NEW_SECRET_TOKEN')
    await wrapper.find('.env-val-input').setValue('sec-123')

    // Run live connection test and pick discovered model
    const testBtn = wrapper.find('.drawer-foot-split > button')
    await testBtn.trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenCalledWith(
      'admin.agent.test',
      expect.objectContaining({
        id: 'my-kimi',
        args: ['acp', '--verbose', '--timeout', '30'],
        envSet: { NEW_SECRET_TOKEN: 'sec-123' },
        envUnset: ['OLD_KEY'],
      }),
    )
    const modelChips = wrapper.findAll('.test-model-chip')
    expect(modelChips).toHaveLength(2)
    await modelChips[0].trigger('click')

    // Save emits full payload including args, envSet, envUnset, picked defaultModel
    await wrapper.find('.drawer-foot-right .btn-primary').trigger('click')
    const emitted = wrapper.emitted('save')
    expect(emitted).toHaveLength(1)
    expect(emitted![0][0]).toMatchObject({
      id: 'my-kimi',
      args: ['acp', '--verbose', '--timeout', '30'],
      envSet: { NEW_SECRET_TOKEN: 'sec-123' },
      envUnset: ['OLD_KEY'],
      defaultModel: 'kimi-k3',
    })
    wrapper.unmount()
  })

  it('SettingsAgentsPane allows admin auth on disabled agents, scans host CLIs, and renders runtime badges', async () => {
    const agents: Agent[] = [
      {
        id: 'codex-staging',
        name: 'Codex Staging',
        backend: 'codex',
        command: '/bin/missing-codex',
        enabled: false,
        adminOnly: true,
        authState: 'signedOut',
        canManageAuth: true,
        commandFound: false,
        hasIsolatedHome: true,
        activeConns: 2,
        inFlightConns: 1,
      },
    ]

    dispatchCommandMock.mockResolvedValueOnce({
      discovered: [
        {
          id: 'minimax',
          name: 'MiniMax Code',
          backend: 'minimax',
          command: '/usr/local/bin/mcode',
          args: ['acp'],
          icon: 'minimax',
          specialty: 'MiniMax',
          defaultEffort: 'medium',
          alreadyRegistered: false,
        },
      ],
    })

    const wrapper = mount(SettingsAgentsPane, {
      props: { agents, isAdmin: true },
    })

    const text = wrapper.text()
    expect(text).toContain('命令缺失')
    expect(text).toContain('独立账号')
    expect(text).toContain('对话中 1')
    expect(text).toContain('已停用')
    // Admin can still log in to a disabled agent before enabling it
    expect(wrapper.find('.agent-login-button').exists()).toBe(true)

    // Non-admin does NOT get auth button for disabled agent
    const userWrap = mount(SettingsAgentsPane, {
      props: { agents, isAdmin: false },
    })
    expect(userWrap.find('.agent-login-button').exists()).toBe(false)
    userWrap.unmount()

    // Trigger host scan and register discovered CLI
    const scanBtn = wrapper.find('.agent-toolbar button')
    await scanBtn.trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenCalledWith('admin.agent.discover', {})
    expect(wrapper.text()).toContain('MiniMax Code')

    await wrapper.find('.disc-row .btn-primary').trigger('click')
    expect(wrapper.emitted('registerDiscovered')).toHaveLength(1)
    wrapper.unmount()
  })

  it('SettingsUsersPane edits per-member allowedAgents and allowedModels', async () => {
    const wrapper = mount(SettingsUsersPane, {
      props: {
        users: [
          {
            id: 2,
            username: 'alice',
            displayName: 'Alice',
            role: 'user',
            disabled: false,
            workspaceRoot: '/ws/alice',
            skillsRoot: '/skills/alice',
            allowedAgents: ['*'],
            allowedModels: ['*'],
            quotaLimit2h: 0,
            quotaLimitDay: 5,
          },
        ],
        agents: [
          { id: 'antigravity', name: 'Antigravity', backend: 'antigravity', enabled: true },
          { id: 'kimi', name: 'Kimi', backend: 'kimi', enabled: true },
          { id: 'codex-team', name: 'Codex Team', backend: 'codex', enabled: true, adminOnly: true },
        ],
      },
    })

    await wrapper.find('button[aria-label="编辑 alice 代理权限"]').trigger('click')
    const modeBtns = wrapper.findAll('.user-perms-bar .set-seg-row .set-seg-chip')
    await modeBtns[1].trigger('click') // 指定代理

    // Admin-only agents are excluded from assignable chips
    const agentChips = wrapper.findAll('.perms-agents-chips .set-seg-chip')
    expect(agentChips).toHaveLength(2)
    await agentChips[1].trigger('click') // select kimi

    await wrapper.find('.perms-models-input').setValue('kimi-*, claude-*')
    await wrapper.find('.user-perms-bar .btn-primary').trigger('click')

    const emitted = wrapper.emitted('updatePermissions')
    expect(emitted).toHaveLength(1)
    expect(emitted![0][1]).toEqual(['kimi'])
    expect(emitted![0][2]).toEqual(['kimi-*', 'claude-*'])
    wrapper.unmount()
  })
})
