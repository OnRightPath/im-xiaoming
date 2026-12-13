// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import AccountQuotaDetail from './AccountQuotaDetail.vue'
import AccountQuotaStatus from './AccountQuotaStatus.vue'
import {
  fetchAccountQuota,
  formatCardExpiry,
  formatResetSchedule,
  getQuotaSnapshot,
  resetAccountQuotaStore,
  resolveQuotaProvider,
} from './useAccountQuota'
import { useAuthStore } from '@/stores/auth'
import * as protocol from '@/kernel/protocol'
import type { User } from '@/kernel/types'

function makeUser(role: 'admin' | 'user', id = role === 'admin' ? 1 : 2): User {
  return {
    id,
    username: role === 'admin' ? 'admin' : 'member',
    displayName: role === 'admin' ? 'Admin' : 'Member',
    role,
    disabled: false,
    workspaceRoot: '/tmp/ws',
    skillsRoot: '/tmp/skills',
    allowedAgents: ['*'],
    quotaLimit2h: 0,
    quotaLimitDay: 0,
  }
}

describe('account quota & reset cards', () => {
  let pinia: ReturnType<typeof createPinia>

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    resetAccountQuotaStore()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    resetAccountQuotaStore()
  })

  it('resolves supported providers including MiniMax custom ACP agents', () => {
    expect(resolveQuotaProvider('codex', 'codex-d4c750f2', 'Codex gmail')).toBe('codex')
    expect(resolveQuotaProvider('custom-acp', 'custom-acp-3c43383b', 'MiniMax Code')).toBe('minimax')
    expect(resolveQuotaProvider('antigravity', 'antigravity', 'Antigravity')).toBe('antigravity')
    expect(resolveQuotaProvider('kimi', 'kimi', 'Kimi')).toBe('kimi')
    expect(resolveQuotaProvider('pi', 'pi', 'Pi')).toBe('')
  })

  it('formats reset countdowns and card expiration timestamps concisely', () => {
    const now = new Date(2026, 11, 12, 10, 0, 0).getTime()
    const in2h30m = new Date(2026, 11, 12, 12, 30, 0).toISOString()
    const in2d3h = new Date(2026, 11, 14, 13, 0, 0).toISOString()
    const in6h = new Date(2026, 11, 12, 16, 0, 0).toISOString()

    expect(formatResetSchedule(in2h30m, now)).toBe('2 小时 30 分后刷新 · 今天 12:30')
    expect(formatResetSchedule(in2d3h, now)).toBe('2 天 3 小时后刷新 · 12月14日 13:00')
    expect(formatCardExpiry(in6h, now)).toBe('6 小时后到期 · 今天 16:00')
    expect(formatCardExpiry(undefined, now)).toBe('长期有效')
  })

  it('renders MiniMax 5h/7d bar and tailors tooltip by admin role', async () => {
    const auth = useAuthStore()
    auth.user = makeUser('user')
    vi.spyOn(protocol, 'apiGet').mockResolvedValue({
      groups: [
        {
          fiveHour: { remaining: 100, resetAt: '2026-12-12T10:00:00Z' },
          week: { remaining: 99, resetAt: '2026-12-15T00:00:00Z' },
        },
      ],
    })

    const wrapper = mount(AccountQuotaStatus, {
      global: { plugins: [pinia] },
      props: {
        backend: 'custom-acp',
        agentId: 'custom-acp-3c43383b',
        agentName: 'MiniMax Code',
      },
    })
    await flushPromises()

    const trigger = wrapper.find('button.account-quota-trigger')
    expect(trigger.exists()).toBe(true)
    expect(trigger.attributes('title')).toBe('点击查看额度刷新时间')
    expect(wrapper.text()).toContain('100%')
    expect(wrapper.text()).toContain('99%')

    auth.user = makeUser('admin')
    await flushPromises()
    expect(trigger.attributes('title')).toBe('点击查看刷新时间与重置卡')

    await trigger.trigger('click')
    expect(wrapper.emitted('toggle')).toHaveLength(1)
    wrapper.unmount()
  })

  it('requires two-step confirmation before an admin consumes a Codex reset card and refreshes quota', async () => {
    const auth = useAuthStore()
    auth.user = makeUser('admin')

    vi.spyOn(protocol, 'apiGet').mockResolvedValue({
      groups: [
        {
          fiveHour: { remaining: 15, resetAt: new Date(Date.now() + 3_600_000).toISOString() },
          week: { remaining: 40, resetAt: new Date(Date.now() + 86_400_000).toISOString() },
        },
      ],
      resetCards: {
        state: 'available',
        availableCount: 2,
        canConsume: true,
        cards: [
          {
            id: 'card-1',
            title: 'Full reset (Weekly + 5 hr)',
            status: 'available',
            expiresAt: new Date(Date.now() + 172_800_000).toISOString(),
            consumable: true,
          },
          {
            id: 'card-2',
            title: 'Full reset (Weekly + 5 hr)',
            status: 'available',
            expiresAt: new Date(Date.now() + 604_800_000).toISOString(),
            consumable: true,
          },
        ],
      },
    })

    const postSpy = vi.spyOn(protocol, 'apiPost').mockResolvedValue({
      outcome: 'reset',
      message: '重置卡已使用，额度已刷新',
      quota: {
        groups: [
          {
            fiveHour: { remaining: 100, resetAt: new Date(Date.now() + 18_000_000).toISOString() },
            week: { remaining: 100, resetAt: new Date(Date.now() + 604_800_000).toISOString() },
          },
        ],
        resetCards: {
          state: 'available',
          availableCount: 1,
          canConsume: true,
          cards: [
            {
              id: 'card-2',
              title: 'Full reset (Weekly + 5 hr)',
              status: 'available',
              expiresAt: new Date(Date.now() + 604_800_000).toISOString(),
              consumable: true,
            },
          ],
        },
      },
    })

    const wrapper = mount(AccountQuotaDetail, {
      global: { plugins: [pinia] },
      props: {
        backend: 'codex',
        agentId: 'codex-1',
        agentName: 'Codex',
      },
    })
    await flushPromises()

    expect(wrapper.text()).toContain('2 张可用')
    expect(wrapper.text()).toContain('完全重置 · 5h 与 7d')

    const firstUse = wrapper.findAll('.qd-act-btn').find((b) => b.text() === '使用')!
    await firstUse.trigger('click')
    expect(postSpy).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('确认使用')

    const confirmBtn = wrapper.find('.qd-act-btn.confirm')
    await confirmBtn.trigger('click')
    await flushPromises()

    expect(postSpy).toHaveBeenCalledWith('/api/account-quota/reset-card/consume', {
      provider: 'codex',
      agentId: 'codex-1',
      cardId: 'card-1',
    })
    expect(wrapper.text()).toContain('重置卡已使用，额度已刷新')
    expect(wrapper.text()).toContain('1 张可用')
    expect(wrapper.text()).toContain('100%')
    wrapper.unmount()
  })

  it('completely hides reset card UI for non-admins even if stale payload has canConsume=true, and hides reset cards for Antigravity', async () => {
    const auth = useAuthStore()
    auth.user = makeUser('user')

    vi.spyOn(protocol, 'apiGet').mockImplementation(async (path: string) => {
      if (path.includes('provider=codex')) {
        return {
          groups: [{ fiveHour: { remaining: 60 }, week: { remaining: 80 } }],
          resetCards: {
            state: 'available',
            availableCount: 1,
            canConsume: true,
            cards: [{ id: 'c1', title: 'Full reset (Weekly + 5 hr)', consumable: true }],
          },
        }
      }
      return {
        groups: [
          { name: 'Gemini Models', fiveHour: { remaining: 100 }, week: { remaining: 71 } },
          { name: 'Claude and GPT models', fiveHour: { remaining: 100 }, week: { remaining: 98 } },
        ],
      }
    })

    const codexView = mount(AccountQuotaDetail, {
      global: { plugins: [pinia] },
      props: { backend: 'codex', agentId: 'codex-ro', agentName: 'Codex' },
    })
    await flushPromises()
    expect(codexView.text()).toContain('60%')
    expect(codexView.text()).toContain('80%')
    expect(codexView.text()).not.toContain('重置卡')
    expect(codexView.find('.qd-cards-section').exists()).toBe(false)
    expect(codexView.find('.qd-act-btn').exists()).toBe(false)
    codexView.unmount()

    auth.user = makeUser('admin')
    const agyView = mount(AccountQuotaDetail, {
      global: { plugins: [pinia] },
      props: { backend: 'antigravity', agentId: 'antigravity', agentName: 'Antigravity', model: 'claude-opus' },
    })
    await flushPromises()
    expect(agyView.text()).not.toContain('重置卡')
    const groupNames = agyView.findAll('.qd-group-name').map((el) => el.text())
    expect(groupNames).toEqual(['Claude and GPT models', 'Gemini Models'])
    agyView.unmount()
  })

  it('clears cached admin quota on logout/login and drops late in-flight admin responses', async () => {
    const auth = useAuthStore()
    auth.user = makeUser('admin')

    let resolveLate!: (value: unknown) => void
    const latePromise = new Promise((resolve) => {
      resolveLate = resolve
    })

    vi.spyOn(protocol, 'apiGet').mockImplementation((path: string) => {
      if (path.includes('agentId=codex-late')) {
        return latePromise as Promise<never>
      }
      return Promise.resolve({
        groups: [{ fiveHour: { remaining: 50 }, week: { remaining: 70 } }],
        resetCards: {
          state: 'available',
          availableCount: 1,
          canConsume: true,
          cards: [{ id: 'c1', title: 'Full reset (Weekly + 5 hr)', consumable: true }],
        },
      })
    })
    vi.spyOn(protocol, 'apiPost').mockImplementation(async (path: string) => {
      if (path === '/api/auth/login') {
        return { user: makeUser('user') }
      }
      return { ok: true }
    })

    await fetchAccountQuota('codex', 'codex-cached', true)
    expect(getQuotaSnapshot('codex', 'codex-cached')?.resetCards?.canConsume).toBe(true)

    const inFlight = fetchAccountQuota('codex', 'codex-late', true)
    await auth.logout()
    expect(getQuotaSnapshot('codex', 'codex-cached')).toBeUndefined()

    await auth.login('member', 'pw')
    resolveLate({
      groups: [{ fiveHour: { remaining: 20 } }],
      resetCards: {
        state: 'available',
        availableCount: 3,
        canConsume: true,
        cards: [{ id: 'c-late', title: 'Full reset (Weekly + 5 hr)', consumable: true }],
      },
    })
    await inFlight
    await flushPromises()

    // Late admin response from before logout must not pollute the non-admin snapshot cache.
    expect(getQuotaSnapshot('codex', 'codex-late')).toBeUndefined()
  })

  it('shows MiniMax login guidance for admins when reset cards require OAuth login, and hides it for non-admins', async () => {
    const auth = useAuthStore()
    auth.user = makeUser('admin')

    vi.spyOn(protocol, 'apiGet').mockResolvedValue({
      groups: [{ fiveHour: { remaining: 100 }, week: { remaining: 99 } }],
      resetCards: { state: 'auth_required', availableCount: 0, canConsume: true },
    })

    const adminView = mount(AccountQuotaDetail, {
      global: { plugins: [pinia] },
      props: { backend: 'custom-acp', agentId: 'custom-acp-3c43383b', agentName: 'MiniMax Code' },
    })
    await flushPromises()

    expect(adminView.text()).toContain('需登录')
    expect(adminView.text()).toContain('mcode login')
    adminView.unmount()

    auth.user = makeUser('user')
    const memberView = mount(AccountQuotaDetail, {
      global: { plugins: [pinia] },
      props: { backend: 'custom-acp', agentId: 'custom-acp-3c43383b', agentName: 'MiniMax Code' },
    })
    await flushPromises()

    expect(memberView.text()).not.toContain('重置卡')
    expect(memberView.text()).not.toContain('mcode login')
    memberView.unmount()
  })
})
