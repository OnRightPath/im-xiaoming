<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  Activity,
  Bot,
  ChartColumn,
  DollarSign,
  Keyboard,
  Plug,
  Plus,
  Shield,
  SlidersHorizontal,
  Sparkles,
  User as UserIcon,
  X,
} from 'lucide-vue-next'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type { Agent, DiscoveredAgent, IsolatedProfile, MCPServer, ProviderTemplate, RelayProfile, User } from '@/kernel/types'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useUiStore } from '@/stores/uiStore'
import { useModalDialog } from '@/utils/useModalDialog'
import SettingsAccountPane from './settings/SettingsAccountPane.vue'
import type { AgentClonePayload } from './settings/SettingsAgentCloneDrawer.vue'
import type { AgentSavePayload } from './settings/SettingsAgentDrawer.vue'
import type { McpSavePayload } from './settings/SettingsMcpDrawer.vue'
import type { PricingRule, PricingSyncStatus } from './settings/SettingsPricingPane.vue'
import type { SkillItem } from './settings/SettingsSkillsPane.vue'
import type SettingsSystemPaneType from './settings/SettingsSystemPane.vue'
import type { SystemSnapshot } from './settings/SettingsSystemPane.vue'
import './settings/settings.css'

const SettingsAgentsPane = defineAsyncComponent(() => import('./settings/SettingsAgentsPane.vue'))
const SettingsAgentDrawer = defineAsyncComponent(() => import('./settings/SettingsAgentDrawer.vue'))
const SettingsAgentCloneDrawer = defineAsyncComponent(() => import('./settings/SettingsAgentCloneDrawer.vue'))
const SettingsMcpPane = defineAsyncComponent(() => import('./settings/SettingsMcpPane.vue'))
const SettingsMcpDrawer = defineAsyncComponent(() => import('./settings/SettingsMcpDrawer.vue'))
const SettingsIsolatedProfilesPane = defineAsyncComponent(() => import('./settings/SettingsIsolatedProfilesPane.vue'))
const SettingsKernelPane = defineAsyncComponent(() => import('./settings/SettingsKernelPane.vue'))
const SettingsPricingPane = defineAsyncComponent(() => import('./settings/SettingsPricingPane.vue'))
const SettingsSkillsPane = defineAsyncComponent(() => import('./settings/SettingsSkillsPane.vue'))
const SettingsSystemPane = defineAsyncComponent(() => import('./settings/SettingsSystemPane.vue'))
const SettingsUsagePane = defineAsyncComponent(() => import('./settings/SettingsUsagePane.vue'))
const SettingsShortcutsPane = defineAsyncComponent(() => import('./settings/SettingsShortcutsPane.vue'))

const emit = defineEmits<{ close: [] }>()
const props = defineProps<{ loginAgentId?: string }>()
const auth = useAuthStore()
const studio = useStudioStore()
const ui = useUiStore()
const epoch = studio.sessionEpoch
let disposed = false
let loadVersion = 0
const sameSession = () => studio.sessionEpoch === epoch

type Tab = 'account' | 'shortcuts' | 'agents' | 'skills' | 'system' | 'pricing' | 'usage' | 'journal'
type AgentsSubTab = 'list' | 'mcp' | 'isolated'
type SystemSubTab = 'settings' | 'family'
type DrawerMode = null | 'agent' | 'clone' | 'mcp' | 'skill' | 'user' | 'pricing'

const tab = ref<Tab>(props.loginAgentId ? 'agents' : ui.settingsSection === 'shortcuts' ? 'shortcuts' : 'account')
const agentsSubTab = ref<AgentsSubTab>('list')
const selectedIsolatedId = ref('')
const systemSubTab = ref<SystemSubTab>('settings')
const drawerMode = ref<DrawerMode>(null)
const drawerEditing = ref(false)
const savingDrawer = ref(false)

const isAdmin = computed(() => auth.user?.role === 'admin')
const userInitials = computed(() =>
  (auth.user?.displayName || auth.user?.username || 'U').slice(0, 1).toUpperCase(),
)

const adminData = ref<{
  users: User[]
  agents: Agent[]
  relays: RelayProfile[]
  isolatedProfiles: IsolatedProfile[]
  mcpServers: MCPServer[]
  providerCatalog: ProviderTemplate[]
  pricing: PricingRule[]
  pricingSync: PricingSyncStatus | null
  sandbox: Record<string, any>
  system: SystemSnapshot | null
}>({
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
const systemPaneRef = ref<InstanceType<typeof SettingsSystemPaneType> | null>(null)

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

const headerMeta = computed(() => {
  switch (tab.value) {
    case 'shortcuts':
      return {
        title: tr('快捷键'),
        sub: tr('搜索命令、打开工作面和编辑器操作'),
        actionLabel: '',
      }
    case 'account':
      return {
        title: tr("账号与外观"),
        sub: `${auth.user?.displayName || auth.user?.username || ''} · ${auth.visualStyle === 'still' ? tr("素映") : tr("流光")}`,
        actionLabel: '',
      }
    case 'agents':
      if (isAdmin.value && agentsSubTab.value === 'mcp') {
        return {
          title: tr("ACP 代理"),
          sub: tr("MCP 工具 · 共 {0} 项自定义服务", [adminData.value.mcpServers.length]),
          actionLabel: tr("新增 MCP"),
        }
      }
      if (isAdmin.value && agentsSubTab.value === 'isolated') {
        return {
          title: tr("ACP 代理"),
          sub: tr("隔离运行环境 · 共 {0} 项配置", [adminData.value.isolatedProfiles.length]),
          actionLabel: '',
        }
      }
      return {
        title: tr("ACP 代理"),
        sub: tr("已启用 {0} / {1} 个代理", [activeAgentsCount.value, visibleAgents.value.length]),
        actionLabel: isAdmin.value ? tr("新建代理") : '',
      }
    case 'skills':
      return {
        title: tr("个人 Skills"),
        sub: tr("共 {0} 项个人技能工作流", [skills.value.length]),
        actionLabel: tr("新建 Skill"),
      }
    case 'system':
      if (systemSubTab.value === 'family') {
        return {
          title: tr("系统管理"),
          sub: tr("家庭组 · 共 {0} 位成员", [adminData.value.users.length]),
          actionLabel: tr("添加成员"),
        }
      }
      return {
        title: tr("系统管理"),
        sub: tr("{0} · 家庭组 {1} 位成员", [adminData.value.system?.privacyEnabled ? tr("隐私引擎已开启") : tr("隐私引擎已停用"), adminData.value.users.length]),
        actionLabel: '',
      }
    case 'pricing':
      return {
        title: tr("模型定价"),
        sub: tr("共 {0} 条计费规则", [adminData.value.pricing.length]),
        actionLabel: tr("覆盖定价"),
      }
    case 'usage':
      return {
        title: tr("用量统计"),
        sub: tr("按成员汇总各代理与模型的花费"),
        actionLabel: '',
      }
    case 'journal':
      return {
        title: tr("内核诊断"),
        sub: tr("事件序列 #{0} · {1} 个快照", [studio.projected.lastSeq, studio.projected.snapshots.length]),
        actionLabel: '',
      }
  }
})

const drawerTitle = computed(() => {
  if (drawerMode.value === 'agent') return drawerEditing.value ? tr("编辑 ACP 代理") : tr("新建 ACP 代理")
  if (drawerMode.value === 'skill') return drawerEditing.value ? tr("编辑 SKILL.md") : tr("新建个人 Skill")
  if (drawerMode.value === 'user') return tr("添加家庭成员")
  if (drawerMode.value === 'pricing') return drawerEditing.value ? tr("编辑模型定价规则") : tr("新增模型定价规则")
  return ''
})

async function loadData() {
  if (disposed || !sameSession()) return
  const version = ++loadVersion
  const sk = await apiGet<{ skills?: SkillItem[] }>('/api/query/skills').catch(() => ({ skills: [] }))
  if (version !== loadVersion || !sameSession()) return
  skills.value = sk.skills || []
  if (isAdmin.value) {
    const ov = await apiGet<any>('/api/query/admin/overview').catch(() => ({}))
    if (version !== loadVersion || !sameSession()) return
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

function switchTab(next: Tab) {
  tab.value = next
  ui.settingsSection = next
  drawerMode.value = null
}

function triggerHeaderAction() {
  if (tab.value === 'agents' && isAdmin.value) {
    if (agentsSubTab.value === 'mcp') {
      openMcpDrawer(null)
    } else {
      openAgentDrawer(null)
    }
  } else if (tab.value === 'skills') {
    openSkillDrawer(null)
  } else if (tab.value === 'system' && systemSubTab.value === 'family' && isAdmin.value) {
    openUserDrawer()
  } else if (tab.value === 'pricing' && isAdmin.value) {
    openPricingDrawer(null)
  }
}

function closeDrawer() {
  drawerMode.value = null
  drawerEditing.value = false
  editingAgent.value = null
  cloningAgent.value = null
  editingMcp.value = null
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
  if (!payload.id.trim() || (!payload.sandboxId && !payload.command.trim()) || savingDrawer.value) return
  savingDrawer.value = true
  try {
    await dispatchCommand(editingAgent.value ? 'admin.agent.upsert' : 'admin.agent.create', { ...payload })
    closeDrawer()
    showToast(tr("已保存 ACP 代理"))
    await loadData()
    if (sameSession()) await studio.boot()
  } catch (err: any) {
    showToast(err?.message || tr("保存代理失败"), 'err')
  } finally {
    savingDrawer.value = false
  }
}

async function saveIsolatedProfile(profile: IsolatedProfile) {
  if (busyIsolatedProfileId.value) return
  const previous = adminData.value.isolatedProfiles.find(p => p.id === profile.id)
  busyIsolatedProfileId.value = profile.id
  try {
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
  } catch (err: any) {
    showToast(err?.message || tr("保存隔离代理配置失败"), 'err')
  } finally {
    busyIsolatedProfileId.value = ''
  }
}

async function cloneAgent(payload: AgentClonePayload) {
  if (!payload.newId.trim() || savingDrawer.value) return
  savingDrawer.value = true
  try {
    await dispatchCommand('admin.agent.clone', { ...payload })
    closeDrawer()
    showToast(tr("已克隆代理 {0}", [payload.name || payload.newId]))
    await loadData()
    if (sameSession()) await studio.boot()
  } catch (err: any) {
    showToast(err?.message || tr("克隆代理失败"), 'err')
  } finally {
    savingDrawer.value = false
  }
}

async function registerDiscoveredAgent(item: DiscoveredAgent) {
  if (busyAgentId.value) return
  busyAgentId.value = item.id
  try {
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
  } catch (err: any) {
    showToast(err?.message || tr("注册代理失败"), 'err')
  } finally {
    busyAgentId.value = ''
  }
}

async function restartAgent(agent: Agent) {
  if (busyAgentId.value) return
  busyAgentId.value = agent.id
  try {
    const res = await dispatchCommand<{ evictedConnections?: number }>('admin.agent.restart', {
      id: agent.id,
      force: false,
    })
    const count = Number(res?.evictedConnections || 0)
    showToast(tr("已回收 {0} 的 {1} 个连接并清空缓存", [agent.name, count]))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("重启代理失败"), 'err')
  } finally {
    busyAgentId.value = ''
  }
}

// ── MCP CRUD ──
function openMcpDrawer(existing: MCPServer | null) {
  drawerEditing.value = Boolean(existing)
  editingMcp.value = existing
  drawerMode.value = 'mcp'
}

async function saveMcp(payload: McpSavePayload) {
  if (!payload.id.trim() || savingDrawer.value) return
  savingDrawer.value = true
  try {
    const res = await dispatchCommand<{ mcpServers?: MCPServer[] }>('admin.mcp.upsert', { ...payload })
    if (Array.isArray(res?.mcpServers)) {
      adminData.value = { ...adminData.value, mcpServers: res.mcpServers }
    }
    closeDrawer()
    showToast(tr("已保存 MCP 服务"))
  } catch (err: any) {
    showToast(err?.message || tr("保存 MCP 服务失败"), 'err')
  } finally {
    savingDrawer.value = false
  }
}

async function toggleMcpEnabled(mcp: MCPServer) {
  if (busyMcpId.value) return
  busyMcpId.value = mcp.id
  try {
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
    if (Array.isArray(res?.mcpServers)) {
      adminData.value = { ...adminData.value, mcpServers: res.mcpServers }
    }
    showToast(nextEnabled ? tr("已启用 MCP {0}", [mcp.name]) : tr("已停用 MCP {0}", [mcp.name]))
  } catch (err: any) {
    showToast(err?.message || tr("更新 MCP 状态失败"), 'err')
  } finally {
    busyMcpId.value = ''
  }
}

async function deleteMcp(id: string) {
  try {
    const res = await dispatchCommand<{ mcpServers?: MCPServer[] }>('admin.mcp.delete', { id })
    if (Array.isArray(res?.mcpServers)) {
      adminData.value = { ...adminData.value, mcpServers: res.mcpServers }
    }
    showToast(tr("已删除 MCP {0}", [id]))
  } catch (err: any) {
    showToast(err?.message || tr("删除 MCP 失败"), 'err')
  }
}

async function toggleAgentEnabled(agent: Agent) {
  if (!agent.command || busyAgentId.value) return
  busyAgentId.value = agent.id
  try {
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
  } catch (err: any) {
    showToast(err?.message || tr("更新代理状态失败"), 'err')
  } finally {
    busyAgentId.value = ''
  }
}

async function deleteAgent(id: string) {
  try {
    await dispatchCommand('admin.agent.delete', { id })
    showToast(tr("已删除代理 {0}", [id]))
    await loadData()
    if (sameSession()) await studio.boot()
  } catch (err: any) {
    showToast(err?.message || tr("删除代理失败"), 'err')
  }
}

async function onAgentAuthChanged(agentId: string) {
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
  } catch (err: any) {
    if (!sameSession()) return
    adminData.value = { ...adminData.value, agents: prevAdminAgents }
    studio.agents = prevStudioAgents
    showToast(err?.message || tr("更新代理排序失败"), 'err')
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
  if (!skillDraft.value.name.trim() || savingDrawer.value) return
  savingDrawer.value = true
  try {
    await dispatchCommand('skills.save', {
      name: skillDraft.value.name.trim(),
      content: skillDraft.value.content,
    })
    closeDrawer()
    showToast(tr("已保存个人 Skill"))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("保存 Skill 失败"), 'err')
  } finally {
    savingDrawer.value = false
  }
}

async function deleteSkill(name: string) {
  try {
    await dispatchCommand('skills.delete', { name })
    showToast(tr("已删除 Skill {0}", [name]))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("删除 Skill 失败"), 'err')
  }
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
  if (!userDraft.value.username.trim() || userDraft.value.password.length < 6 || savingDrawer.value) return
  savingDrawer.value = true
  try {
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
  } catch (err: any) {
    showToast(err?.message || tr("创建账号失败"), 'err')
  } finally {
    savingDrawer.value = false
  }
}

async function deleteUser(u: User) {
  if (!isAdmin.value || u.role !== 'user' || u.id === auth.user?.id || busyUserId.value != null) return
  busyUserId.value = u.id
  try {
    await dispatchCommand('admin.user.delete', { id: u.id })
    adminData.value.users = adminData.value.users.filter(user => user.id !== u.id)
    showToast(tr("已删除家庭成员 @{0}", [u.username]))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("删除家庭成员失败"), 'err')
  } finally {
    busyUserId.value = null
  }
}

async function toggleUserDisabled(u: User) {
  busyUserId.value = u.id
  try {
    await dispatchCommand('admin.user.update', { id: u.id, disabled: !u.disabled })
    showToast(u.disabled ? tr("已重新启用 @{0}", [u.username]) : tr("已禁用 @{0}", [u.username]))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("更新账号状态失败"), 'err')
  } finally {
    busyUserId.value = null
  }
}

async function resetUserPassword(u: User, password: string) {
  busyUserId.value = u.id
  try {
    await dispatchCommand('admin.user.update', { id: u.id, password })
    showToast(tr("已重置 @{0} 的密码", [u.username]))
  } catch (err: any) {
    showToast(err?.message || tr("重置密码失败"), 'err')
  } finally {
    busyUserId.value = null
  }
}

async function updateUserQuota(u: User, quotaLimitDay: number) {
  busyUserId.value = u.id
  try {
    await dispatchCommand('admin.user.update', { id: u.id, quotaLimitDay })
    showToast(tr("已更新 @{0} 每日额度", [u.username]))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("更新额度失败"), 'err')
  } finally {
    busyUserId.value = null
  }
}

async function updateUserPermissions(u: User, allowedAgents: string[], allowedModels: string[]) {
  busyUserId.value = u.id
  try {
    await dispatchCommand('admin.user.update', { id: u.id, allowedAgents, allowedModels })
    showToast(tr("已更新 @{0} 的代理权限", [u.username]))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("更新成员权限失败"), 'err')
  } finally {
    busyUserId.value = null
  }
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
  if (!pricingDraft.value.modelPattern.trim() || savingDrawer.value) return
  savingDrawer.value = true
  try {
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
  } catch (err: any) {
    showToast(err?.message || tr("保存定价失败"), 'err')
  } finally {
    savingDrawer.value = false
  }
}

async function deletePricing(modelPattern: string) {
  try {
    await dispatchCommand('admin.pricing.delete', { modelPattern })
    showToast(tr("已删除定价规则 {0}", [modelPattern]))
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("删除定价失败"), 'err')
  }
}

async function syncPricingNow() {
  if (syncingPricing.value) return
  syncingPricing.value = true
  try {
    const res = await dispatchCommand<any>('admin.pricing.sync', {})
    const count = res?.status?.lastSyncCount || 0
    const source = res?.status?.source || 'llmapiprices.xyz'
    showToast(
      res?.warning
        ? tr("线上拉取失败，已回退内置目录 {0} 条", [count])
        : tr("已从 {0} 同步 {1} 条定价", [source, count]),
    )
    await loadData()
  } catch (err: any) {
    showToast(err?.message || tr("同步模型定价失败"), 'err')
  } finally {
    syncingPricing.value = false
  }
}

async function updateSystem(patch: Record<string, any>, key: string) {
  if (savingSystemKey.value) return
  savingSystemKey.value = key
  try {
    const res = await dispatchCommand<any>('admin.system.update', patch)
    if (res?.system) {
      adminData.value = { ...adminData.value, system: res.system }
    }
    if (res?.privacy || res?.system) {
      studio.kernelInfo = {
        ...studio.kernelInfo,
        ...(res?.privacy ? { privacy: res.privacy } : {}),
        ...(typeof res?.system?.threadAutoArchiveDays === 'number'
          ? { threadAutoArchiveDays: res.system.threadAutoArchiveDays }
          : {}),
      }
    }
    if (res?.warning) {
      showToast(tr("配置已保存，容器联动提示：{0}", [res.warning]), 'err')
    } else if (key === 'privacyEnabled') {
      showToast(patch.privacyEnabled ? tr("已全局开启隐私引擎并启动容器") : tr("已全局关闭隐私引擎并停止容器"))
    } else {
      showToast(tr("已保存系统设置"))
    }
  } catch (err: any) {
    showToast(err?.message || tr("更新系统设置失败"), 'err')
  } finally {
    savingSystemKey.value = ''
  }
}

async function reclaimSystem() {
  if (reclaimingSystem.value) return
  reclaimingSystem.value = true
  try {
    const res = await dispatchCommand<any>('admin.system.reclaim', {})
    if (res?.system) {
      adminData.value = { ...adminData.value, system: res.system }
    }
    const conns = Number(res?.evictedConnections || 0)
    const journals = Number(res?.evictedJournals || 0)
    showToast(tr("已回收 {0} 个空闲代理连接与 {1} 个日志句柄", [conns, journals]))
  } catch (err: any) {
    showToast(err?.message || tr("回收空闲资源失败"), 'err')
  } finally {
    reclaimingSystem.value = false
  }
}

const dialogEl = ref<HTMLElement | null>(null)

function dismissTopLayer(): boolean {
  if (drawerMode.value) {
    closeDrawer()
    return true
  }
  if (systemPaneRef.value?.hasOpenInlineEditor()) {
    systemPaneRef.value.closeInlineEditor()
    return true
  }
  emit('close')
  return true
}

useModalDialog({
  containerRef: dialogEl,
  onDismiss: dismissTopLayer,
  autoFocus: false,
})

onMounted(() => {
  void loadData()
})

onBeforeUnmount(() => {
  disposed = true
  loadVersion++
  if (toastTimer) clearTimeout(toastTimer)
})
</script>

<template>
  <div
    ref="dialogEl"
    class="set-backdrop"
    role="dialog"
    aria-modal="true"
    :aria-label="tr('工作台设置')"
    tabindex="-1"
    @mousedown.self="emit('close')"
  >
    <div class="set-shell">
      <!-- Island 1: Detached Floating Navigation Capsule -->
      <aside class="set-island set-nav-island">
        <button
          type="button"
          class="set-user-anchor"
          @click="switchTab('account')"
        >
          <span class="set-avatar">{{ userInitials }}</span>
          <span class="set-user-meta">
            <span class="set-user-name">{{ auth.user?.displayName || auth.user?.username }}</span>
            <span class="set-user-handle mono">@{{ auth.user?.username }}</span>
          </span>
        </button>

        <nav class="set-nav-scroll" :aria-label="tr('设置分类')">
          <div class="set-nav-sec">{{ tr("工作台") }}</div>
          <button
            type="button"
            class="set-nav-item"
            :class="{ active: tab === 'account' }"
            @click="switchTab('account')"
          >
            <UserIcon :size="15" class="set-nav-ic" />
            <span class="set-nav-label">{{ tr("账号与外观") }}</span>
          </button>
          <button
            type="button"
            class="set-nav-item"
            :class="{ active: tab === 'shortcuts' }"
            @click="switchTab('shortcuts')"
          >
            <Keyboard :size="15" class="set-nav-ic" />
            <span class="set-nav-label">{{ tr('快捷键') }}</span>
          </button>
          <button
            type="button"
            class="set-nav-item"
            :class="{ active: tab === 'agents' }"
            @click="switchTab('agents')"
          >
            <Bot :size="15" class="set-nav-ic" />
            <span class="set-nav-label">{{ tr("ACP 代理") }}</span>
            <span class="set-nav-count">{{ visibleAgents.length }}</span>
          </button>
          <button
            type="button"
            class="set-nav-item"
            :class="{ active: tab === 'skills' }"
            @click="switchTab('skills')"
          >
            <Sparkles :size="15" class="set-nav-ic" />
            <span class="set-nav-label">{{ tr("个人 Skills") }}</span>
            <span class="set-nav-count">{{ skills.length }}</span>
          </button>
          <button
            v-if="!isAdmin"
            type="button"
            class="set-nav-item"
            :class="{ active: tab === 'journal' }"
            @click="switchTab('journal')"
          >
            <Activity :size="15" class="set-nav-ic" />
            <span class="set-nav-label">{{ tr("内核诊断") }}</span>
          </button>

          <template v-if="isAdmin">
            <div class="set-nav-sec">{{ tr("系统治理") }}</div>
            <button
              type="button"
              class="set-nav-item"
              :class="{ active: tab === 'system' }"
              @click="switchTab('system')"
            >
              <SlidersHorizontal :size="15" class="set-nav-ic" />
              <span class="set-nav-label">{{ tr("系统管理") }}</span>
            </button>
            <button
              type="button"
              class="set-nav-item"
              :class="{ active: tab === 'pricing' }"
              @click="switchTab('pricing')"
            >
              <DollarSign :size="15" class="set-nav-ic" />
              <span class="set-nav-label">{{ tr("模型定价") }}</span>
              <span class="set-nav-count">{{ adminData.pricing.length }}</span>
            </button>
            <button
              type="button"
              class="set-nav-item"
              :class="{ active: tab === 'usage' }"
              @click="switchTab('usage')"
            >
              <ChartColumn :size="15" class="set-nav-ic" />
              <span class="set-nav-label">{{ tr("用量统计") }}</span>
            </button>
            <button
              type="button"
              class="set-nav-item"
              :class="{ active: tab === 'journal' }"
              @click="switchTab('journal')"
            >
              <Activity :size="15" class="set-nav-ic" />
              <span class="set-nav-label">{{ tr("内核诊断") }}</span>
            </button>
          </template>
        </nav>

        <div class="set-nav-foot">
          <span class="mono">V4 · {{ auth.version }}</span>
          <span class="set-kbd">Esc</span>
        </div>
      </aside>

      <!-- Island 2: Detached Main Content Crystal Sheet -->
      <section class="set-island set-main-island">
        <header class="set-main-head">
          <div class="set-head-titles">
            <h2 class="set-head-title">{{ headerMeta.title }}</h2>
            <span class="set-head-sub">{{ headerMeta.sub }}</span>
          </div>
          <div class="set-head-ops">
            <button
              v-if="headerMeta.actionLabel"
              type="button"
              class="glass-pill-btn"
              @click="triggerHeaderAction"
            >
              <Plus :size="13.5" />
              <span>{{ headerMeta.actionLabel }}</span>
            </button>
            <button
              type="button"
              class="icon-btn set-close-btn"
              :title="tr('关闭设置')"
              @click="emit('close')"
            >
              <X :size="16" />
            </button>
          </div>
        </header>

        <div class="set-main-body">
          <SettingsShortcutsPane v-if="tab === 'shortcuts'" />
          <SettingsAccountPane
            v-else-if="tab === 'account'"
            @notify="(msg, tone) => showToast(msg, tone)"
            @close="emit('close')"
          />

          <div v-else-if="tab === 'agents'" class="set-stack">
            <div v-if="isAdmin" class="set-seg-row" role="tablist" :aria-label="tr('ACP 代理视图')">
              <button
                type="button"
                role="tab"
                class="set-seg-chip agents-sub-chip"
                :aria-selected="agentsSubTab === 'list'"
                :class="{ active: agentsSubTab === 'list' }"
                @click="agentsSubTab = 'list'"
              >
                <Bot :size="13.5" />
                <span>{{ tr("代理列表") }}</span>
                <span class="agents-sub-count mono">{{ visibleAgents.length }}</span>
              </button>
              <button
                type="button"
                role="tab"
                class="set-seg-chip agents-sub-chip"
                :aria-selected="agentsSubTab === 'mcp'"
                :class="{ active: agentsSubTab === 'mcp' }"
                @click="agentsSubTab = 'mcp'"
              >
                <Plug :size="13.5" />
                <span>{{ tr("MCP 工具") }}</span>
                <span class="agents-sub-count mono">{{ adminData.mcpServers.length }}</span>
              </button>
              <button
                type="button"
                role="tab"
                class="set-seg-chip agents-sub-chip"
                :aria-selected="agentsSubTab === 'isolated'"
                :class="{ active: agentsSubTab === 'isolated' }"
                @click="agentsSubTab = 'isolated'"
              >
                <Shield :size="13.5" />
                <span>{{ tr("隔离运行环境") }}</span>
                <span class="agents-sub-count mono">{{ adminData.isolatedProfiles.length }}</span>
              </button>
            </div>

            <SettingsAgentsPane
              v-if="!isAdmin || agentsSubTab === 'list'"
              :agents="visibleAgents"
              :is-admin="isAdmin"
              :busy-id="busyAgentId"
              :reordering="reorderingAgents"
              :login-agent-id="props.loginAgentId"
              :auth-needed-ids="studio.agentAuthNeeded"
              @auth-changed="onAgentAuthChanged($event)"
              @edit="openAgentDrawer($event)"
              @clone="openCloneDrawer($event)"
              @restart="restartAgent($event)"
              @register-discovered="registerDiscoveredAgent($event)"
              @toggle-enabled="toggleAgentEnabled($event)"
              @delete="deleteAgent($event)"
              @reorder="reorderAgents($event)"
            />

            <SettingsIsolatedProfilesPane
              v-else-if="agentsSubTab === 'isolated'"
              :profiles="adminData.isolatedProfiles"
              :relays="adminData.relays"
              :initial-id="selectedIsolatedId"
              :busy-id="busyIsolatedProfileId"
              @save="saveIsolatedProfile"
            />

            <SettingsMcpPane
              v-else
              :servers="adminData.mcpServers"
              :busy-id="busyMcpId"
              @edit="openMcpDrawer($event)"
              @toggle-enabled="toggleMcpEnabled($event)"
              @delete="deleteMcp($event)"
            />
          </div>

          <SettingsSkillsPane
            v-else-if="tab === 'skills'"
            :skills="skills"
            @open="openSkillDrawer($event)"
            @delete="deleteSkill($event)"
          />

          <SettingsSystemPane
            v-else-if="tab === 'system' && isAdmin"
            ref="systemPaneRef"
            v-model:sub-tab="systemSubTab"
            :system="adminData.system"
            :users="adminData.users"
            :agents="adminData.agents"
            :current-username="auth.user?.username"
            :busy-user-id="busyUserId"
            :saving-key="savingSystemKey"
            :reclaiming="reclaimingSystem"
            @update-system="updateSystem"
            @reclaim="reclaimSystem"
            @delete-user="deleteUser"
            @toggle-disabled="toggleUserDisabled($event)"
            @reset-password="resetUserPassword"
            @update-quota="updateUserQuota"
            @update-permissions="updateUserPermissions"
          />

          <SettingsPricingPane
            v-else-if="tab === 'pricing' && isAdmin"
            :pricing="adminData.pricing"
            :pricing-sync="adminData.pricingSync"
            :syncing="syncingPricing"
            @sync="syncPricingNow"
            @edit="openPricingDrawer($event)"
            @delete="deletePricing($event)"
          />

          <SettingsUsagePane v-else-if="tab === 'usage' && isAdmin" />

          <SettingsKernelPane
            v-else-if="tab === 'journal'"
            @notify="(msg, tone) => showToast(msg, tone)"
          />
        </div>

        <!-- Right Slide-Over Sub-Drawer for Creating & Editing -->
        <Transition name="set-drawer">
          <div
            v-if="drawerMode"
            class="set-drawer-veil"
            @mousedown.self="closeDrawer"
          >
            <SettingsAgentDrawer
              v-if="drawerMode === 'agent'"
              :agent="editingAgent"
              :templates="adminData.providerCatalog"
              :agents="adminData.agents"
              :profiles="adminData.isolatedProfiles"
              :relays="adminData.relays"
              @relays="adminData.relays = $event"
              :saving="savingDrawer"
              @close="closeDrawer"
              @save="saveAgent"
            />
            <SettingsAgentCloneDrawer
              v-else-if="drawerMode === 'clone' && cloningAgent"
              :source="cloningAgent"
              :saving="savingDrawer"
              @close="closeDrawer"
              @clone="cloneAgent"
            />
            <SettingsMcpDrawer
              v-else-if="drawerMode === 'mcp'"
              :mcp="editingMcp"
              :agents="adminData.agents"
              :saving="savingDrawer"
              @close="closeDrawer"
              @save="saveMcp"
            />
            <div v-else class="set-drawer" :class="{ wide: drawerMode === 'skill' }">
              <div class="set-drawer-head">
                <h3 class="set-drawer-title">{{ drawerTitle }}</h3>
                <button type="button" class="icon-btn set-close-btn" @click="closeDrawer">
                  <X :size="15" />
                </button>
              </div>

              <!-- Drawer: Skill -->
              <div v-if="drawerMode === 'skill'" class="set-drawer-body">
                <label class="set-field-group">
                  <span class="set-field-label">{{ tr("技能目录名") }}</span>
                  <input
                    v-model="skillDraft.name"
                    class="field mono"
                    :disabled="drawerEditing"
                    :placeholder="tr('kebab-case 标识，如 paper-review')"
                  />
                </label>
                <label class="set-field-group skill-editor-group">
                  <span class="set-field-label">{{ tr("SKILL.md 指令内容") }}</span>
                  <textarea
                    v-model="skillDraft.content"
                    rows="16"
                    class="field mono skill-textarea"
                    :placeholder="tr('编写技能触发条件、执行步骤与输出约束')"
                  />
                </label>
              </div>

              <!-- Drawer: Create User -->
              <div v-else-if="drawerMode === 'user'" class="set-drawer-body">
                <div class="set-field-grid2">
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("用户名") }}</span>
                    <input v-model="userDraft.username" class="field mono" :placeholder="tr('字母数字与下划线')" />
                  </label>
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("显示昵称") }}</span>
                    <input v-model="userDraft.displayName" class="field" :placeholder="tr('成员姓名或代号')" />
                  </label>
                </div>

                <div class="set-field-grid2">
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("初始密码") }}</span>
                    <input
                      v-model="userDraft.password"
                      type="password"
                      class="field"
                      :placeholder="tr('至少 6 位')"
                      autocomplete="new-password"
                    />
                  </label>
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("每日额度 USD") }}</span>
                    <input
                      v-model.number="userDraft.quotaLimitDay"
                      type="number"
                      min="0"
                      step="1"
                      class="field mono"
                      :placeholder="tr('0 表示不限额')"
                    />
                  </label>
                </div>

                <div class="set-field-group">
                  <span class="set-field-label">{{ tr("账号角色") }}</span>
                  <div class="set-seg-row">
                    <button
                      type="button"
                      class="set-seg-chip"
                      :class="{ active: userDraft.role === 'user' }"
                      @click="userDraft.role = 'user'"
                    > {{ tr("成员") }} </button>
                    <button
                      type="button"
                      class="set-seg-chip"
                      :class="{ active: userDraft.role === 'admin' }"
                      @click="userDraft.role = 'admin'"
                    > {{ tr("管理员") }} </button>
                  </div>
                </div>
              </div>

              <!-- Drawer: Pricing -->
              <div v-else-if="drawerMode === 'pricing'" class="set-drawer-body">
                <label class="set-field-group">
                  <span class="set-field-label">{{ tr("模型匹配模式") }}</span>
                  <input
                    v-model="pricingDraft.modelPattern"
                    class="field mono"
                    :disabled="drawerEditing"
                    :placeholder="tr('支持通配符，如 claude-*')"
                  />
                </label>

                <div class="set-field-grid2">
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("输入单价 USD / 1M") }}</span>
                    <input v-model.number="pricingDraft.inputPerMUsd" type="number" step="0.01" min="0" class="field mono" />
                  </label>
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("输出单价 USD / 1M") }}</span>
                    <input v-model.number="pricingDraft.outputPerMUsd" type="number" step="0.01" min="0" class="field mono" />
                  </label>
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("缓存命中 USD / 1M") }}</span>
                    <input v-model.number="pricingDraft.cachePerMUsd" type="number" step="0.001" min="0" class="field mono" />
                  </label>
                  <label class="set-field-group">
                    <span class="set-field-label">{{ tr("固定单轮 USD") }}</span>
                    <input v-model.number="pricingDraft.perTurnUsd" type="number" step="0.001" min="0" class="field mono" />
                  </label>
                </div>
              </div>

              <div class="set-drawer-foot">
                <button type="button" class="btn btn-ghost" @click="closeDrawer">{{ tr("取消") }}</button>
                <button
                  v-if="drawerMode === 'skill'"
                  type="button"
                  class="btn btn-primary"
                  :disabled="savingDrawer || !skillDraft.name.trim()"
                  @click="saveSkill"
                >
                  {{ savingDrawer ? tr("保存中") : tr("保存 Skill") }}
                </button>
                <button
                  v-else-if="drawerMode === 'user'"
                  type="button"
                  class="btn btn-primary"
                  :disabled="savingDrawer || !userDraft.username.trim() || userDraft.password.length < 6"
                  @click="createUser"
                >
                  {{ savingDrawer ? tr("创建中") : tr("创建账号") }}
                </button>
                <button
                  v-else-if="drawerMode === 'pricing'"
                  type="button"
                  class="btn btn-primary"
                  :disabled="savingDrawer || !pricingDraft.modelPattern.trim()"
                  @click="savePricing"
                >
                  {{ savingDrawer ? tr("保存中") : tr("保存定价") }}
                </button>
              </div>
            </div>
          </div>
        </Transition>

        <!-- Floating Capsule Toast -->
        <Transition name="set-toast-fade">
          <div v-if="toast" class="set-toast" :class="{ err: toast.tone === 'err' }">
            <span class="set-toast-dot" />
            <span>{{ toast.text }}</span>
          </div>
        </Transition>
      </section>
    </div>
  </div>
</template>

<style scoped>
.skill-editor-group {
  flex: 1;
  min-height: 0;
}

.skill-textarea {
  min-height: 300px;
  line-height: 1.6;
  font-size: 12.5px;
  resize: vertical;
}

.agents-sub-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.agents-sub-count {
  font-size: 11px;
  opacity: 0.72;
}
@media (max-width: 480px) {
  .agents-sub-chip { height: 36px; padding-inline: 9px; }
  .agents-sub-count { display: none; }
}
</style>
