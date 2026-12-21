import { computed, getCurrentScope, onScopeDispose, ref, type Ref } from 'vue'
import { t as tr } from '@/i18n'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type {
  Agent,
  DiscoveredAgent,
  IsolatedProfile,
  MCPServer,
  ProviderTemplate,
  RelayProfile,
  User,
} from '@/kernel/types'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import type { AgentClonePayload } from './SettingsAgentCloneDrawer.vue'
import type { AgentSavePayload } from './SettingsAgentDrawer.vue'
import type { McpSavePayload } from './SettingsMcpDrawer.vue'
import type { PricingRule, PricingSyncStatus } from './SettingsPricingPane.vue'
import type { SkillItem } from './SettingsSkillsPane.vue'
import type { SystemSnapshot } from './SettingsSystemPane.vue'

export type AgentsSubTab = 'list' | 'mcp' | 'isolated'
export type SystemSubTab = 'settings' | 'family'
export type DrawerMode = null | 'agent' | 'clone' | 'mcp' | 'skill' | 'user' | 'pricing'

export interface AdminData {
  users: User[]
  agents: Agent[]
  relays: RelayProfile[]
  isolatedProfiles: IsolatedProfile[]
  mcpServers: MCPServer[]
  providerCatalog: ProviderTemplate[]
  pricing: PricingRule[]
  pricingSync: PricingSyncStatus | null
  sandbox: Record<string, unknown>
  system: SystemSnapshot | null
}

export interface AdminOverviewResponse {
  users?: User[]
  agents?: Agent[]
  relays?: RelayProfile[]
  isolatedProfiles?: IsolatedProfile[]
  mcpServers?: MCPServer[]
  providerCatalog?: ProviderTemplate[]
  pricing?: PricingRule[]
  pricingSync?: PricingSyncStatus | null
  sandbox?: Record<string, unknown>
  system?: SystemSnapshot | null
}

interface PricingSyncResponse {
  status?: PricingSyncStatus
  warning?: string
}

interface SystemUpdateResponse {
  system?: SystemSnapshot
}

interface SystemReclaimResponse {
  system?: SystemSnapshot
  evictedConnections?: number
  evictedJournals?: number
}

export function useSettingsModal() {
  const auth = useAuthStore()
  const studio = useStudioStore()
  const epoch = studio.sessionEpoch
  let disposed = false
  let loadVersion = 0
  const sameSession = () => studio.sessionEpoch === epoch

  const agentsSubTab = ref<AgentsSubTab>('list')
  const selectedIsolatedId = ref('')
  const systemSubTab = ref<SystemSubTab>('settings')
  const drawerMode = ref<DrawerMode>(null)
  const drawerEditing = ref(false)
  const savingDrawer = ref(false)

  const isAdmin = computed(() => auth.user?.role === 'admin')

  const adminData = ref<AdminData>({
    users: [],
    agents: [],
    relays: [],
    isolatedProfiles: [],
    mcpServers: [],
    providerCatalog: [],
    pricing: [],
    pricingSync: null,
    sandbox: {},
    system: null,
  })
  const skills = ref<SkillItem[]>([])
  const syncingPricing = ref(false)
  const savingSystemKey = ref('')
  const reclaimingSystem = ref(false)
  const busyAgentId = ref('')
  const busyIsolatedProfileId = ref('')
  const busyMcpId = ref('')
  const reorderingAgents = ref(false)
  const busyUserId = ref<number | null>(null)

  // Floating capsule toast state
  const toast = ref<{ text: string; tone: 'ok' | 'err' } | null>(null)
  let toastTimer: ReturnType<typeof setTimeout> | null = null

  function showToast(text: string, tone: 'ok' | 'err' = 'ok') {
    if (disposed || !sameSession()) return
    toast.value = { text, tone }
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = setTimeout(() => {
      toast.value = null
      toastTimer = null
    }, 3200)
  }

  // Drawer drafts
  const editingAgent = ref<Agent | null>(null)
  const cloningAgent = ref<Agent | null>(null)
  const editingMcp = ref<MCPServer | null>(null)

  const skillDraft = ref({
    name: '',
    content: '',
  })

  const userDraft = ref({
    username: '',
    displayName: '',
    password: '',
    role: 'user' as 'user' | 'admin',
    quotaLimitDay: 5,
  })

  const pricingDraft = ref({
    modelPattern: '',
    inputPerMUsd: 0,
    outputPerMUsd: 0,
    cachePerMUsd: 0,
    perTurnUsd: 0,
  })

  const visibleAgents = computed<Agent[]>(() =>
    isAdmin.value && adminData.value.agents.length ? adminData.value.agents : studio.agents,
  )

  const activeAgentsCount = computed(
    () => visibleAgents.value.filter((a) => a.enabled !== false).length,
  )

  async function loadData() {
    if (disposed || !sameSession()) return
    const version = ++loadVersion
    const sk = await apiGet<{ skills?: SkillItem[] }>('/api/query/skills').catch(() => ({ skills: [] }))
    if (disposed || version !== loadVersion || !sameSession()) return
    skills.value = sk.skills || []
    if (isAdmin.value) {
      const ov = await apiGet<AdminOverviewResponse>('/api/query/admin/overview').catch(
        (): AdminOverviewResponse => ({}),
      )
      if (disposed || version !== loadVersion || !sameSession()) return
      adminData.value = {
        users: ov.users || [],
        agents: ov.agents || [],
        relays: ov.relays || [],
        isolatedProfiles: ov.isolatedProfiles || [],
        mcpServers: ov.mcpServers || [],
        providerCatalog: ov.providerCatalog || [],
        pricing: ov.pricing || [],
        pricingSync: ov.pricingSync || null,
        sandbox: ov.sandbox || {},
        system: ov.system || null,
      }
    }
  }

  function closeDrawer() {
    drawerMode.value = null
    drawerEditing.value = false
    editingAgent.value = null
    cloningAgent.value = null
    editingMcp.value = null
  }

  async function runDrawerSave(fallbackError: string, action: () => Promise<void>) {
    if (savingDrawer.value) return
    savingDrawer.value = true
    try {
      await action()
    } catch (err: unknown) {
      showToast(extractErrorMessage(err, fallbackError), 'err')
    } finally {
      savingDrawer.value = false
    }
  }

  async function runBusyId(
    busyRef: Ref<string>,
    id: string,
    fallbackError: string,
    action: () => Promise<void>,
  ) {
    if (busyRef.value) return
    busyRef.value = id
    try {
      await action()
    } catch (err: unknown) {
      showToast(extractErrorMessage(err, fallbackError), 'err')
    } finally {
      busyRef.value = ''
    }
  }

  async function runBusyFlag(flagRef: Ref<boolean>, fallbackError: string, action: () => Promise<void>) {
    if (flagRef.value) return
    flagRef.value = true
    try {
      await action()
    } catch (err: unknown) {
      showToast(extractErrorMessage(err, fallbackError), 'err')
    } finally {
      flagRef.value = false
    }
  }

  async function runUserAction(userId: number, fallbackError: string, action: () => Promise<void>) {
    busyUserId.value = userId
    try {
      await action()
    } catch (err: unknown) {
      showToast(extractErrorMessage(err, fallbackError), 'err')
    } finally {
      busyUserId.value = null
    }
  }

  async function runToastAction(fallbackError: string, action: () => Promise<void>) {
    try {
      await action()
    } catch (err: unknown) {
      showToast(extractErrorMessage(err, fallbackError), 'err')
    }
  }

  // ── Agents CRUD ──
  function openAgentDrawer(existing: Agent | null) {
    if (existing?.backend === 'isolated' && existing.builtin) {
      selectedIsolatedId.value = existing.id
      agentsSubTab.value = 'isolated'
      return
    }
    drawerEditing.value = Boolean(existing)
    editingAgent.value = existing
    drawerMode.value = 'agent'
  }

  function openCloneDrawer(source: Agent) {
    cloningAgent.value = source
    drawerEditing.value = false
    drawerMode.value = 'clone'
  }

  async function saveAgent(payload: AgentSavePayload) {
    if (!payload.id.trim() || (!payload.sandboxId && !payload.command.trim())) return
    await runDrawerSave(tr("保存代理失败"), async () => {
      await dispatchCommand(editingAgent.value ? 'admin.agent.upsert' : 'admin.agent.create', { ...payload })
      closeDrawer()
      if (sameSession()) studio.invalidateAgentMeta(payload.id)
      showToast(tr("已保存 ACP 代理"))
      await loadData()
      if (sameSession()) await studio.boot()
    })
  }

  async function saveIsolatedProfile(profile: IsolatedProfile) {
    const previous = adminData.value.isolatedProfiles.find((p) => p.id === profile.id)
    await runBusyId(busyIsolatedProfileId, profile.id, tr("保存隔离代理配置失败"), async () => {
      const res = await dispatchCommand<{ profiles?: IsolatedProfile[]; evictedConnections?: number }>(
        'admin.isolated.profile.update',
        { ...profile },
      )
      if (disposed || !sameSession()) return
      if (Array.isArray(res?.profiles)) {
        adminData.value = { ...adminData.value, isolatedProfiles: res.profiles }
      }
      selectedIsolatedId.value = profile.id
      if ((previous?.credential || '') !== profile.credential || !res?.profiles) await loadData()
      showToast(tr("隔离代理配置已保存；已关闭 {0} 个活动连接", [Number(res?.evictedConnections || 0)]))
    })
  }

  async function cloneAgent(payload: AgentClonePayload) {
    if (!payload.newId.trim()) return
    await runDrawerSave(tr("克隆代理失败"), async () => {
      await dispatchCommand('admin.agent.clone', { ...payload })
      closeDrawer()
      showToast(tr("已克隆代理 {0}", [payload.name || payload.newId]))
      await loadData()
      if (sameSession()) await studio.boot()
    })
  }

  async function registerDiscoveredAgent(item: DiscoveredAgent) {
    await runBusyId(busyAgentId, item.id, tr("注册代理失败"), async () => {
      await dispatchCommand('admin.agent.create', {
        id: item.id,
        name: item.name,
        backend: item.backend,
        command: item.command,
        args: item.args,
        envSet: item.env,
        icon: item.icon,
        specialty: item.specialty,
        defaultEffort: item.defaultEffort,
        enabled: true,
      })
      showToast(tr("已注册代理 {0}", [item.name]))
      await loadData()
      if (sameSession()) await studio.boot()
    })
  }

  async function restartAgent(agent: Agent) {
    await runBusyId(busyAgentId, agent.id, tr("重启代理失败"), async () => {
      const res = await dispatchCommand<{ evictedConnections?: number }>('admin.agent.restart', {
        id: agent.id,
        force: false,
      })
      const count = Number(res?.evictedConnections || 0)
      if (sameSession()) studio.invalidateAgentMeta(agent.id)
      showToast(tr("已回收 {0} 的 {1} 个连接并清空缓存", [agent.name, count]))
      await loadData()
    })
  }

  // ── MCP CRUD ──
  function openMcpDrawer(existing: MCPServer | null) {
    drawerEditing.value = Boolean(existing)
    editingMcp.value = existing
    drawerMode.value = 'mcp'
  }

  async function saveMcp(payload: McpSavePayload) {
    if (!payload.id.trim()) return
    await runDrawerSave(tr("保存 MCP 服务失败"), async () => {
      const res = await dispatchCommand<{ mcpServers?: MCPServer[] }>('admin.mcp.upsert', { ...payload })
      if (sameSession()) studio.invalidateAgentMeta()
      if (Array.isArray(res?.mcpServers)) {
        adminData.value = { ...adminData.value, mcpServers: res.mcpServers }
      }
      closeDrawer()
      showToast(tr("已保存 MCP 服务"))
    })
  }

  async function toggleMcpEnabled(mcp: MCPServer) {
    await runBusyId(busyMcpId, mcp.id, tr("更新 MCP 状态失败"), async () => {
      const nextEnabled = mcp.enabled === false
      const res = await dispatchCommand<{ mcpServers?: MCPServer[] }>('admin.mcp.upsert', {
        id: mcp.id,
        name: mcp.name,
        transport: mcp.transport,
        command: mcp.command,
        args: mcp.args,
        url: mcp.url,
        applyToAll: mcp.applyToAll,
        agentIds: mcp.agentIds,
        enabled: nextEnabled,
      })
      if (sameSession()) studio.invalidateAgentMeta()
      if (Array.isArray(res?.mcpServers)) {
        adminData.value = { ...adminData.value, mcpServers: res.mcpServers }
      }
      showToast(nextEnabled ? tr("已启用 MCP {0}", [mcp.name]) : tr("已停用 MCP {0}", [mcp.name]))
    })
  }

  async function deleteMcp(id: string) {
    await runToastAction(tr("删除 MCP 失败"), async () => {
      const res = await dispatchCommand<{ mcpServers?: MCPServer[] }>('admin.mcp.delete', { id })
      if (sameSession()) studio.invalidateAgentMeta()
      if (Array.isArray(res?.mcpServers)) {
        adminData.value = { ...adminData.value, mcpServers: res.mcpServers }
      }
      showToast(tr("已删除 MCP {0}", [id]))
    })
  }

  async function toggleAgentEnabled(agent: Agent) {
    if (!agent.command) return
    await runBusyId(busyAgentId, agent.id, tr("更新代理状态失败"), async () => {
      const nextEnabled = agent.enabled === false
      await dispatchCommand('admin.agent.upsert', {
        id: agent.id,
        name: agent.name,
        backend: agent.backend,
        command: agent.command,
        args: agent.args,
        icon: agent.icon,
        specialty: agent.specialty,
        defaultModel: agent.defaultModel,
        defaultEffort: agent.defaultEffort,
        models: agent.models,
        systemPrompt: agent.systemPrompt,
        adminOnly: Boolean(agent.adminOnly),
        enabled: nextEnabled,
      })
      showToast(nextEnabled ? tr("已启用 {0}", [agent.name]) : tr("已停用 {0}", [agent.name]))
      await loadData()
      if (sameSession()) await studio.boot()
    })
  }

  async function deleteAgent(id: string) {
    await runToastAction(tr("删除代理失败"), async () => {
      await dispatchCommand('admin.agent.delete', { id })
      if (sameSession()) studio.invalidateAgentMeta(id)
      showToast(tr("已删除代理 {0}", [id]))
      await loadData()
      if (sameSession()) await studio.boot()
    })
  }

  async function onAgentAuthChanged(agentId: string) {
    studio.invalidateAgentMeta(agentId)
    await Promise.all([
      studio.loadAgentMeta(agentId, true),
      loadData(),
      studio.boot(),
    ])
  }

  async function reorderAgents(ids: string[]) {
    if (!isAdmin.value || reorderingAgents.value || ids.length < 2) return
    const prevAdminAgents = [...adminData.value.agents]
    const prevStudioAgents = [...studio.agents]
    const orderIndex = new Map(ids.map((id, i) => [id, i]))
    const sortByIds = (list: Agent[]) =>
      [...list].sort((a, b) => {
        const ai = orderIndex.get(a.id) ?? Number.MAX_SAFE_INTEGER
        const bi = orderIndex.get(b.id) ?? Number.MAX_SAFE_INTEGER
        return ai - bi
      })

    adminData.value = { ...adminData.value, agents: sortByIds(adminData.value.agents) }
    studio.agents = sortByIds(studio.agents)
    reorderingAgents.value = true
    try {
      const res = await dispatchCommand<{ agents?: Agent[] }>('admin.agent.reorder', { ids })
      if (Array.isArray(res?.agents)) {
        adminData.value = { ...adminData.value, agents: res.agents }
      }
      showToast(tr("已更新代理排序"))
      if (sameSession()) await studio.boot()
    } catch (err: unknown) {
      if (!sameSession()) return
      adminData.value = { ...adminData.value, agents: prevAdminAgents }
      studio.agents = prevStudioAgents
      showToast(extractErrorMessage(err, tr("更新代理排序失败")), 'err')
    } finally {
      reorderingAgents.value = false
    }
  }

  // ── Skills CRUD ──
  function openSkillDrawer(existing: SkillItem | null) {
    drawerEditing.value = Boolean(existing)
    skillDraft.value = existing
      ? { name: existing.name, content: existing.content }
      : { name: '', content: '' }
    drawerMode.value = 'skill'
  }

  async function saveSkill() {
    if (!skillDraft.value.name.trim()) return
    await runDrawerSave(tr("保存 Skill 失败"), async () => {
      await dispatchCommand('skills.save', {
        name: skillDraft.value.name.trim(),
        content: skillDraft.value.content,
      })
      closeDrawer()
      showToast(tr("已保存个人 Skill"))
      await loadData()
    })
  }

  async function deleteSkill(name: string) {
    await runToastAction(tr("删除 Skill 失败"), async () => {
      await dispatchCommand('skills.delete', { name })
      showToast(tr("已删除 Skill {0}", [name]))
      await loadData()
    })
  }

  // ── Users CRUD ──
  function openUserDrawer() {
    drawerEditing.value = false
    userDraft.value = {
      username: '',
      displayName: '',
      password: '',
      role: 'user',
      quotaLimitDay: 5,
    }
    drawerMode.value = 'user'
  }

  async function createUser() {
    if (!userDraft.value.username.trim() || userDraft.value.password.length < 6) return
    await runDrawerSave(tr("创建账号失败"), async () => {
      await dispatchCommand('admin.user.create', {
        username: userDraft.value.username.trim(),
        displayName: userDraft.value.displayName.trim(),
        password: userDraft.value.password,
        role: userDraft.value.role,
        quotaLimitDay: Number(userDraft.value.quotaLimitDay) || 0,
        allowedAgents: ['*'],
      })
      closeDrawer()
      showToast(tr("已添加家庭成员"))
      await loadData()
    })
  }

  async function deleteUser(u: User) {
    if (!isAdmin.value || u.role !== 'user' || u.id === auth.user?.id || busyUserId.value != null) return
    await runUserAction(u.id, tr("删除家庭成员失败"), async () => {
      await dispatchCommand('admin.user.delete', { id: u.id })
      adminData.value.users = adminData.value.users.filter((user) => user.id !== u.id)
      showToast(tr("已删除家庭成员 @{0}", [u.username]))
      await loadData()
    })
  }

  async function toggleUserDisabled(u: User) {
    await runUserAction(u.id, tr("更新账号状态失败"), async () => {
      await dispatchCommand('admin.user.update', { id: u.id, disabled: !u.disabled })
      showToast(u.disabled ? tr("已重新启用 @{0}", [u.username]) : tr("已禁用 @{0}", [u.username]))
      await loadData()
    })
  }

  async function resetUserPassword(u: User, password: string) {
    await runUserAction(u.id, tr("重置密码失败"), async () => {
      await dispatchCommand('admin.user.update', { id: u.id, password })
      showToast(tr("已重置 @{0} 的密码", [u.username]))
    })
  }

  async function updateUserQuota(u: User, quotaLimitDay: number) {
    await runUserAction(u.id, tr("更新额度失败"), async () => {
      await dispatchCommand('admin.user.update', { id: u.id, quotaLimitDay })
      showToast(tr("已更新 @{0} 每日额度", [u.username]))
      await loadData()
    })
  }

  async function updateUserPermissions(u: User, allowedAgents: string[], allowedModels: string[]) {
    await runUserAction(u.id, tr("更新成员权限失败"), async () => {
      await dispatchCommand('admin.user.update', { id: u.id, allowedAgents, allowedModels })
      showToast(tr("已更新 @{0} 的代理权限", [u.username]))
      await loadData()
    })
  }

  // ── Pricing CRUD ──
  function openPricingDrawer(existing: PricingRule | null) {
    drawerEditing.value = Boolean(existing)
    pricingDraft.value = existing
      ? {
          modelPattern: existing.modelPattern,
          inputPerMUsd: existing.inputPerMUsd || 0,
          outputPerMUsd: existing.outputPerMUsd || 0,
          cachePerMUsd: existing.cachePerMUsd || 0,
          perTurnUsd: existing.perTurnUsd || 0,
        }
      : {
          modelPattern: '',
          inputPerMUsd: 0,
          outputPerMUsd: 0,
          cachePerMUsd: 0,
          perTurnUsd: 0,
        }
    drawerMode.value = 'pricing'
  }

  async function savePricing() {
    if (!pricingDraft.value.modelPattern.trim()) return
    await runDrawerSave(tr("保存定价失败"), async () => {
      await dispatchCommand('admin.pricing.upsert', {
        modelPattern: pricingDraft.value.modelPattern.trim(),
        inputPerMUsd: Number(pricingDraft.value.inputPerMUsd) || 0,
        outputPerMUsd: Number(pricingDraft.value.outputPerMUsd) || 0,
        cachePerMUsd: Number(pricingDraft.value.cachePerMUsd) || 0,
        perTurnUsd: Number(pricingDraft.value.perTurnUsd) || 0,
      })
      closeDrawer()
      showToast(tr("已保存模型定价规则"))
      await loadData()
    })
  }

  async function deletePricing(modelPattern: string) {
    await runToastAction(tr("删除定价失败"), async () => {
      await dispatchCommand('admin.pricing.delete', { modelPattern })
      showToast(tr("已删除定价规则 {0}", [modelPattern]))
      await loadData()
    })
  }

  async function syncPricingNow() {
    await runBusyFlag(syncingPricing, tr("同步模型定价失败"), async () => {
      const res = await dispatchCommand<PricingSyncResponse>('admin.pricing.sync', {})
      const count = res?.status?.lastSyncCount || 0
      const source = res?.status?.source || 'llmapiprices.xyz'
      showToast(
        res?.warning
          ? tr("线上拉取失败，已回退内置目录 {0} 条", [count])
          : tr("已从 {0} 同步 {1} 条定价", [source, count]),
      )
      await loadData()
    })
  }

  async function updateSystem(patch: Record<string, unknown>, key: string) {
    await runBusyId(savingSystemKey, key, tr("更新系统设置失败"), async () => {
      const res = await dispatchCommand<SystemUpdateResponse>('admin.system.update', patch)
      if (res?.system) {
        adminData.value = { ...adminData.value, system: res.system }
        if (typeof res.system.threadAutoArchiveDays === 'number') {
          studio.kernelInfo = { ...studio.kernelInfo, threadAutoArchiveDays: res.system.threadAutoArchiveDays }
        }
      }
      showToast(tr("已保存系统设置"))
    })
  }

  async function reclaimSystem() {
    await runBusyFlag(reclaimingSystem, tr("回收空闲资源失败"), async () => {
      const res = await dispatchCommand<SystemReclaimResponse>('admin.system.reclaim', {})
      if (res?.system) {
        adminData.value = { ...adminData.value, system: res.system }
      }
      const conns = Number(res?.evictedConnections || 0)
      const journals = Number(res?.evictedJournals || 0)
      showToast(tr("已回收 {0} 个空闲代理连接与 {1} 个日志句柄", [conns, journals]))
    })
  }

  function dispose() {
    disposed = true
    loadVersion++
    if (toastTimer) {
      clearTimeout(toastTimer)
      toastTimer = null
    }
  }

  if (getCurrentScope()) {
    onScopeDispose(dispose)
  }

  return {
    agentsSubTab,
    selectedIsolatedId,
    systemSubTab,
    drawerMode,
    drawerEditing,
    savingDrawer,
    isAdmin,
    adminData,
    skills,
    syncingPricing,
    savingSystemKey,
    reclaimingSystem,
    busyAgentId,
    busyIsolatedProfileId,
    busyMcpId,
    reorderingAgents,
    busyUserId,
    toast,
    showToast,
    editingAgent,
    cloningAgent,
    editingMcp,
    skillDraft,
    userDraft,
    pricingDraft,
    visibleAgents,
    activeAgentsCount,
    loadData,
    closeDrawer,
    openAgentDrawer,
    openCloneDrawer,
    saveAgent,
    saveIsolatedProfile,
    cloneAgent,
    registerDiscoveredAgent,
    restartAgent,
    openMcpDrawer,
    saveMcp,
    toggleMcpEnabled,
    deleteMcp,
    toggleAgentEnabled,
    deleteAgent,
    onAgentAuthChanged,
    reorderAgents,
    openSkillDrawer,
    saveSkill,
    deleteSkill,
    openUserDrawer,
    createUser,
    deleteUser,
    toggleUserDisabled,
    resetUserPassword,
    updateUserQuota,
    updateUserPermissions,
    openPricingDrawer,
    savePricing,
    deletePricing,
    syncPricingNow,
    updateSystem,
    reclaimSystem,
  }
}
