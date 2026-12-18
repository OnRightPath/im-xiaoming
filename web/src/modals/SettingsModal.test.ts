// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setLocale } from '@/i18n'
import { setUiScale } from '@/utils/uiScale'
import SettingsModal from './SettingsModal.vue'
import { useAuthStore, VISUAL_STYLE_KEY } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: any[]) => apiGetMock(...args),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
}))

describe('SettingsModal dual-island workspace settings', () => {
  afterEach(() => {
    setLocale('zh-CN')
    setUiScale('standard')
  })
  beforeEach(() => {
    setActivePinia(createPinia())
    apiGetMock.mockReset()
    dispatchCommandMock.mockReset()
    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/skills') {
        return Promise.resolve({
          skills: [{ name: 'paper-polish', content: '---\nname: paper-polish\ndescription: 润色学术论文\n---\n步骤内容' }],
        })
      }
      if (path === '/api/query/admin/overview') {
        return Promise.resolve({
          users: [
            {
              id: 1,
              username: 'alice',
              displayName: 'Alice',
              role: 'admin',
              disabled: false,
              workspaceRoot: '/home/alice/projects/alice',
              skillsRoot: '/home/alice/.im-xiaoming/skills/alice',
              allowedAgents: ['*'],
              quotaLimit2h: 0,
              quotaLimitDay: 20,
            },
          ],
          agents: [
            {
              id: 'agy',
              name: 'Antigravity',
              backend: 'antigravity',
              command: '/usr/local/bin/agy',
              defaultModel: 'gemini-4-neon',
              enabled: true,
              builtin: true,
            },
          ],
          pricing: [
            { modelPattern: 'claude-sonnet-*', inputPerMUsd: 3, outputPerMUsd: 15, cachePerMUsd: 0.3 },
          ],
          pricingSync: { source: 'llmapiprices.xyz', intervalHours: 6 },
          sandbox: { bwrapAvailable: true, mode: 'bwrap' },
          system: {
            privacyEnabled: true,
            privacyFailClosed: false,
            privacyFUSENER: false,
            privacyActiveUsers: 2,
            privacyTotalUsers: 2,
            privacyContainer: {
              managed: true,
              containerName: 'im-xiaoming-pasteguard',
              exists: true,
              running: true,
              state: 'running',
              restartPolicy: 'unless-stopped',
              memoryUsage: '1.54GiB',
            },
            acpIdleMinutes: 10,
            acpActiveConnections: 2,
            acpInFlightConnections: 0,
            threadAutoArchiveDays: 15,
            nonAdminAuthPolicy: 'shared-ro',
          },
        })
      }
      return Promise.resolve({})
    })
  })

  it('renders the admin sections in order without the V1 migration tab', async () => {
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice/projects/alice',
      skillsRoot: '/home/alice/.im-xiaoming/skills/alice',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 20,
    }

    const wrapper = mount(SettingsModal)
    await flushPromises()

    const text = wrapper.text()
    expect(text).not.toContain('V1')
    expect(text).not.toContain('迁移')
    expect(text).not.toContain('多租户')
    expect(wrapper.findAll('.set-nav-item').map((el) => el.find('.set-nav-label').text())).toEqual([
      '账号与外观',
      '快捷键',
      'ACP 代理',
      '个人 Skills',
      '系统管理',
      '模型定价',
      '用量统计',
      '内核诊断',
    ])
    wrapper.unmount()
  })

  it('selects visual effects without changing the day/night palette', async () => {
    const auth = useAuthStore()
    auth.theme = 'dark'
    const wrapper = mount(SettingsModal)
    try {
      await flushPromises()
      const [flow, still] = wrapper.findAll('.theme-card')
      expect(flow.text()).toContain('流光')
      expect(flow.attributes('aria-pressed')).toBe('true')
      expect(still.text()).toContain('素映')
      expect(still.text()).toContain('省电')
      expect(wrapper.findAll('.theme-preview.dark-prev')).toHaveLength(2)
      await still.trigger('click')
      expect(still.attributes('aria-pressed')).toBe('true')
      expect(wrapper.get('.set-head-sub').text()).toContain('素映')
      expect(auth.theme).toBe('dark')
      expect(useAuthStore(createPinia()).visualStyle).toBe('still')
      await flow.trigger('click')
      expect(auth.visualStyle).toBe('flow')
      expect(auth.theme).toBe('dark')
    } finally {
      wrapper.unmount()
      localStorage.removeItem(VISUAL_STYLE_KEY)
    }
  })

  it('switches language immediately across settings and preserves account and skill content', async () => {
    const auth = useAuthStore()
    auth.user = { id: 1, username: '小明', displayName: '小明', role: 'admin' } as any
    const wrapper = mount(SettingsModal)
    await flushPromises()
    await wrapper.find('#interface-language').setValue('en-US')
    expect(wrapper.find('.set-head-title').text()).toBe('Account & appearance')
    expect(wrapper.find('.acc-name').text()).toBe('小明')
    expect(wrapper.text()).toContain('Interface language')
    expect(wrapper.text()).toContain('Sign out')
    expect(wrapper.findAll('.set-nav-label').map((el) => el.text())).toContain('Personal Skills')
    const skills = wrapper.findAll('.set-nav-item').find((el) => el.text().includes('Personal Skills'))!
    await skills.trigger('click')
    await vi.waitFor(() => expect(wrapper.find('.set-row.interactive').exists()).toBe(true))
    await wrapper.find('.set-row.interactive').trigger('click')
    expect((wrapper.find('.skill-textarea').element as HTMLTextAreaElement).value).toContain('润色学术论文')
    setLocale('zh-CN')
    await flushPromises()
    expect(wrapper.find('.set-head-title').text()).toBe('个人 Skills')
    wrapper.unmount()
  })

  it('opens right slide-over drawer on edit and lets Escape dismiss drawer before modal', async () => {
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice/projects/alice',
      skillsRoot: '/home/alice/.im-xiaoming/skills/alice',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 20,
    }

    const wrapper = mount(SettingsModal, { attachTo: document.body })
    await flushPromises()

    // Switch to Skills tab and open existing skill in drawer
    const skillsBtn = wrapper.findAll('.set-nav-item').find((el) => el.text().includes('个人 Skills'))
    await skillsBtn!.trigger('click')
    await vi.waitFor(() => {
      expect(wrapper.find('.set-row.interactive').exists()).toBe(true)
    })
    await wrapper.find('.set-row.interactive').trigger('click')

    expect(wrapper.find('.set-drawer').exists()).toBe(true)
    expect((wrapper.find('.skill-textarea').element as HTMLTextAreaElement).value).toContain('润色学术论文')

    // First Escape closes sub-drawer only
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.find('.set-drawer').exists()).toBe(false)
    expect(wrapper.emitted('close')).toBeFalsy()

    // Second Escape closes SettingsModal
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.emitted('close')).toHaveLength(1)

    wrapper.unmount()
  })

  it('toggles privacy protection from account pane and syncs with kernel diagnostic pane', async () => {
    const auth = useAuthStore()
    const studio = useStudioStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice/projects/alice',
      skillsRoot: '/home/alice/.im-xiaoming/skills/alice',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 20,
      privacyEnabled: true,
    }
    studio.kernelInfo = {
      privacy: {
        enabled: true,
        serverEnabled: true,
        userEnabled: true,
        healthy: true,
      },
    }

    dispatchCommandMock.mockImplementation((type: string, payload: any) => {
      if (type === 'user.privacy.set') {
        const enabled = Boolean(payload?.enabled)
        return Promise.resolve({
          ok: true,
          privacyEnabled: enabled,
          privacy: {
            enabled,
            serverEnabled: true,
            userEnabled: enabled,
            healthy: enabled,
          },
        })
      }
      return Promise.resolve({})
    })

    const wrapper = mount(SettingsModal)
    await flushPromises()

    const privacySwitch = wrapper.find('button[aria-label="切换隐私保护"]')
    expect(privacySwitch.exists()).toBe(true)
    expect(privacySwitch.attributes('aria-checked')).toBe('true')
    expect(wrapper.text()).toContain('PasteGuard 运行中')

    // Turn privacy OFF from account pane
    await privacySwitch.trigger('click')
    await flushPromises()

    expect(dispatchCommandMock).toHaveBeenCalledWith('user.privacy.set', { enabled: false })
    expect(privacySwitch.attributes('aria-checked')).toBe('false')
    expect(wrapper.text()).toContain('已关闭')
    expect(auth.user?.privacyEnabled).toBe(false)

    // Switch to kernel diagnostic pane and verify synced state, then turn ON again
    const kernelBtn = wrapper.findAll('.set-nav-item').find((el) => el.text().includes('内核诊断'))
    await kernelBtn!.trigger('click')
    await vi.waitFor(() => {
      expect(wrapper.find('button[aria-label="切换隐私保护"]').exists()).toBe(true)
    })

    const kernelSwitch = wrapper.find('button[aria-label="切换隐私保护"]')
    expect(kernelSwitch.exists()).toBe(true)
    expect(kernelSwitch.attributes('aria-checked')).toBe('false')
    expect(wrapper.text()).toContain('已关闭')

    await kernelSwitch.trigger('click')
    await flushPromises()

    expect(dispatchCommandMock).toHaveBeenCalledWith('user.privacy.set', { enabled: true })
    expect(kernelSwitch.attributes('aria-checked')).toBe('true')
    expect(wrapper.text()).toContain('PasteGuard 运行中')
    expect(auth.user?.privacyEnabled).toBe(true)

    wrapper.unmount()
  })

  it('requires confirmation to delete an ordinary member and keeps the row on failure', async () => {
    const { users } = await apiGetMock('/api/query/admin/overview')
    useAuthStore().user = users[0]
    users.push({ ...users[0], id: 2, username: 'admin2' })
    users.push({ ...users[0], id: 3, username: 'bob', role: 'user', disabled: true })
    apiGetMock.mockImplementation(async path => path === '/api/query/admin/overview' ? { users } : {})
    const wrapper = mount(SettingsModal)
    await flushPromises()
    await wrapper.findAll('.set-nav-item').find(el => el.text().includes('系统管理'))!.trigger('click')
    await vi.waitFor(() => expect(wrapper.text()).toContain('全局隐私引擎'))
    await wrapper.findAll('button[role="tab"]').find(el => el.text().includes('家庭组'))!.trigger('click')

    expect(wrapper.findAll('.user-item .set-del-btn')).toHaveLength(1)
    const button = wrapper.get('button[aria-label="删除家庭成员 @bob"]')
    await button.trigger('click')
    expect(wrapper.get('.delete-message').text()).toContain('@bob')
    await wrapper.get('.user-inline-bar .btn-ghost').trigger('click')
    expect(wrapper.find('.delete-message').exists()).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()

    dispatchCommandMock.mockRejectedValueOnce(new Error('删除失败'))
    await button.trigger('click')
    await wrapper.get('.user-inline-bar .btn-danger').trigger('click')
    await flushPromises()
    expect(wrapper.get('.set-toast').text()).toBe('删除失败')
    expect(wrapper.findAll('.user-item')).toHaveLength(3)

    dispatchCommandMock.mockImplementationOnce(async () => {
      users.pop()
      return { ok: true, id: 3 }
    })
    await button.trigger('click')
    await wrapper.get('.user-inline-bar .btn-danger').trigger('click')
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('admin.user.delete', { id: 3 })
    expect(wrapper.findAll('.user-item')).toHaveLength(2)
    expect(wrapper.text()).toContain('家庭组 · 共 2 位成员')
    wrapper.unmount()
  })

  it('manages global privacy engine and family group inside admin system tab', async () => {
    const auth = useAuthStore()
    const studio = useStudioStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice/projects/alice',
      skillsRoot: '/home/alice/.im-xiaoming/skills/alice',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 20,
      privacyEnabled: true,
    }
    studio.kernelInfo = {
      privacy: {
        enabled: true,
        serverEnabled: true,
        userEnabled: true,
        healthy: true,
      },
    }

    dispatchCommandMock.mockImplementation((type: string, payload: any) => {
      if (type === 'admin.system.update') {
        const nextEnabled = Boolean(payload?.privacyEnabled)
        return Promise.resolve({
          ok: true,
          system: {
            privacyEnabled: nextEnabled,
            privacyFailClosed: false,
            privacyFUSENER: false,
            privacyActiveUsers: 2,
            privacyTotalUsers: 2,
            privacyContainer: {
              managed: true,
              containerName: 'im-xiaoming-pasteguard',
              exists: true,
              running: nextEnabled,
              state: nextEnabled ? 'running' : 'exited',
              restartPolicy: nextEnabled ? 'unless-stopped' : 'no',
            },
            acpIdleMinutes: 10,
            acpActiveConnections: 0,
            acpInFlightConnections: 0,
            threadAutoArchiveDays: 15,
            nonAdminAuthPolicy: 'shared-ro',
          },
          privacy: {
            enabled: nextEnabled,
            serverEnabled: nextEnabled,
            userEnabled: nextEnabled,
            healthy: nextEnabled,
          },
        })
      }
      if (type === 'admin.system.reclaim') {
        return Promise.resolve({
          ok: true,
          evictedConnections: 2,
          evictedJournals: 1,
        })
      }
      return Promise.resolve({})
    })

    const wrapper = mount(SettingsModal)
    await flushPromises()

    // Open admin System Management tab
    const sysBtn = wrapper.findAll('.set-nav-item').find((el) => el.text().includes('系统管理'))
    expect(sysBtn).toBeTruthy()
    await sysBtn!.trigger('click')
    await vi.waitFor(() => {
      expect(wrapper.text()).toContain('全局隐私引擎')
    })

    expect(wrapper.text()).toContain('全局隐私引擎')
    expect(wrapper.text()).toContain('容器运行中 · 1.54GiB')
    expect(wrapper.text()).toContain('家庭组')
    expect(wrapper.text()).not.toContain('多租户')

    // Toggle global privacy engine OFF
    const globalSwitch = wrapper.find('button[aria-label="切换全局隐私引擎"]')
    expect(globalSwitch.attributes('aria-checked')).toBe('true')
    await globalSwitch.trigger('click')
    await flushPromises()

    expect(dispatchCommandMock).toHaveBeenCalledWith('admin.system.update', { privacyEnabled: false })
    expect(globalSwitch.attributes('aria-checked')).toBe('false')
    expect(wrapper.text()).toContain('容器已停止')
    expect(studio.kernelInfo.privacy?.serverEnabled).toBe(false)

    // Switch to Family Group sub-tab inside System Management
    const familyTab = wrapper.findAll('button[role="tab"]').find((el) => el.text().includes('家庭组'))
    expect(familyTab).toBeTruthy()
    await familyTab!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('添加成员')
    expect(wrapper.text()).toContain('@alice')

    // Header action opens Add Family Member drawer
    const addBtn = wrapper.find('.glass-pill-btn')
    await addBtn.trigger('click')
    await flushPromises()
    expect(wrapper.find('.set-drawer-title').text()).toBe('添加家庭成员')

    wrapper.unmount()
  })

  it('persists reordered agents via admin.agent.reorder and rolls back on failure', async () => {
    const auth = useAuthStore()
    const studio = useStudioStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice/projects/alice',
      skillsRoot: '/home/alice/.im-xiaoming/skills/alice',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 20,
    }
    const initialAgents = [
      { id: 'agy', name: 'Antigravity', backend: 'antigravity', command: '/usr/local/bin/agy', enabled: true },
      { id: 'codex', name: 'Codex', backend: 'codex', command: '/usr/local/bin/codex', enabled: true },
      { id: 'codex-relay', name: 'Codex Relay', backend: 'codex', command: '/usr/local/bin/codex', enabled: true, adminOnly: true },
    ]
    studio.agents = [...initialAgents]
    vi.spyOn(studio, 'boot').mockResolvedValue()

    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/skills') return Promise.resolve({ skills: [] })
      if (path === '/api/query/admin/overview') {
        return Promise.resolve({ users: [], agents: initialAgents, pricing: [], sandbox: {}, system: null })
      }
      return Promise.resolve({})
    })

    dispatchCommandMock.mockResolvedValueOnce({
      ok: true,
      agents: [initialAgents[0], initialAgents[2], initialAgents[1]],
    })

    const wrapper = mount(SettingsModal)
    await flushPromises()

    const agentsTab = wrapper.findAll('.set-nav-item').find((el) => el.text().includes('ACP 代理'))!
    await agentsTab.trigger('click')
    await vi.waitFor(() => {
      expect(wrapper.findAll('.agent-drag-handle')).toHaveLength(3)
    })

    await wrapper.findAll('.agent-drag-handle')[2].trigger('keydown', { key: 'ArrowUp' })
    await flushPromises()

    expect(dispatchCommandMock).toHaveBeenCalledWith('admin.agent.reorder', {
      ids: ['agy', 'codex-relay', 'codex'],
    })
    expect(wrapper.findAll('.set-row').map((r) => r.attributes('data-agent-id'))).toEqual([
      'agy',
      'codex-relay',
      'codex',
    ])
    expect(studio.agents.map((a) => a.id)).toEqual(['agy', 'codex-relay', 'codex'])

    // Verify rollback when server rejects reorder
    dispatchCommandMock.mockRejectedValueOnce(new Error('save failed'))
    await wrapper.findAll('.agent-drag-handle')[1].trigger('keydown', { key: 'ArrowUp' })
    await flushPromises()

    expect(wrapper.findAll('.set-row').map((r) => r.attributes('data-agent-id'))).toEqual([
      'agy',
      'codex-relay',
      'codex',
    ])
    expect(studio.agents.map((a) => a.id)).toEqual(['agy', 'codex-relay', 'codex'])

    wrapper.unmount()
  })

  it('switches interface text size tiers from account pane and updates document ui scale', async () => {
    const auth = useAuthStore()
    auth.user = { id: 1, username: 'alice', displayName: 'Alice', role: 'admin' } as any
    const wrapper = mount(SettingsModal)
    await flushPromises()

    const radios = wrapper.findAll('.scale-seg-btn')
    expect(radios.map((r) => r.text())).toEqual(['标准', '舒适', '大字'])
    expect(radios[0].attributes('aria-checked')).toBe('true')

    await radios[2].trigger('click')
    expect(document.documentElement.getAttribute('data-ui-scale')).toBe('large')
    expect(radios[2].attributes('aria-checked')).toBe('true')

    await wrapper.find('#interface-language').setValue('en-US')
    expect(wrapper.text()).toContain('Interface text size')
    expect(wrapper.findAll('.scale-seg-btn').map((r) => r.text())).toEqual(['Standard', 'Comfortable', 'Large'])

    wrapper.unmount()
  })

  it('lets admins edit registered isolated runtime profiles from ACP settings', async () => {
    const auth = useAuthStore()
    auth.user = { id: 1, username: 'alice', displayName: 'Alice', role: 'admin' } as any
    const profile = {
      id: 'isolated-claude',
      name: 'Claude',
      image: 'local/claude:1',
      command: ['claude-agent-acp'],
      ssh: '',
      socks: '127.0.0.1:9050',
      hosts: ['api.anthropic.com'],
      credential: 'ANTHROPIC_API_KEY',
    }
    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/skills') return Promise.resolve({ skills: [] })
      if (path === '/api/query/admin/overview') {
        return Promise.resolve({ users: [], agents: [], isolatedProfiles: [profile], mcpServers: [], pricing: [] })
      }
      return Promise.resolve({})
    })
    const updated = { ...profile, hosts: [...profile.hosts, 'claude.ai'] }
    dispatchCommandMock.mockResolvedValueOnce({ profiles: [updated], evictedConnections: 1 })

    const wrapper = mount(SettingsModal)
    await flushPromises()
    await wrapper.findAll('.set-nav-item').find((el) => el.text().includes('ACP 代理'))!.trigger('click')
    await flushPromises()
    const isolatedTab = wrapper.findAll('[role="tab"]').find((el) => el.text().includes('隔离运行环境'))!
    await isolatedTab.trigger('click')
    await flushPromises()
    await vi.waitFor(() => expect(wrapper.find('.isolated-editor').exists()).toBe(true))

    expect(wrapper.text()).toContain('isolated-claude')
    await wrapper.get('.isolated-editor input[value="claude.ai"]').setValue(true)
    await wrapper.get('.isolated-editor').trigger('submit')
    await flushPromises()

    expect(dispatchCommandMock).toHaveBeenCalledWith('admin.isolated.profile.update', updated)
    expect(wrapper.get('.isolated-editor button[type="submit"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('已关闭 1 个活动连接')
    wrapper.unmount()
  })

  it('opens the selected isolated agent directly from the list without exposing the regular agent drawer', async () => {
    const auth = useAuthStore()
    auth.user = { id: 1, username: 'alice', displayName: 'Alice', role: 'admin' } as any
    const isolatedProfiles = ['first', 'second'].map(name => ({
      id: 'isolated-' + name, name, image: 'local/test:1', command: ['agent'],
    }))
    const agents = isolatedProfiles.map(({ id, name }) => ({ id, name, command: 'isolated:' + id, backend: 'isolated', builtin: true }))
    apiGetMock.mockImplementation(async (path: string) => path === '/api/query/admin/overview' ? { agents, isolatedProfiles } : {})
    const wrapper = mount(SettingsModal)
    await flushPromises()
    await wrapper.findAll('.set-nav-item').find(el => el.text().includes('ACP 代理'))!.trigger('click')
    await vi.waitFor(() => expect(wrapper.find('[aria-label="编辑 second 的隔离环境"]').exists()).toBe(true))
    await wrapper.get('[aria-label="编辑 second 的隔离环境"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('.isolated-editor select[name="profile"]').element as HTMLSelectElement).value).toBe('isolated-second')
    expect(wrapper.find('.set-drawer').exists()).toBe(false)
    wrapper.unmount()
  })
})
