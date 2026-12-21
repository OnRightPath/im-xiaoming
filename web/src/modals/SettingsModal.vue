<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, onMounted, ref } from 'vue'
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
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useUiStore } from '@/stores/uiStore'
import { useModalDialog } from '@/utils/useModalDialog'
import SettingsAccountPane from './settings/SettingsAccountPane.vue'
import type SettingsSystemPaneType from './settings/SettingsSystemPane.vue'
import { useSettingsModal } from './settings/useSettingsModal'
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

type Tab = 'account' | 'shortcuts' | 'agents' | 'skills' | 'system' | 'pricing' | 'usage' | 'journal'

const tab = ref<Tab>(props.loginAgentId ? 'agents' : ui.settingsSection === 'shortcuts' ? 'shortcuts' : 'account')
const systemPaneRef = ref<InstanceType<typeof SettingsSystemPaneType> | null>(null)

const {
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
} = useSettingsModal()

const userInitials = computed(() =>
  (auth.user?.displayName || auth.user?.username || 'U').slice(0, 1).toUpperCase(),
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
        sub: tr("家庭组 · 共 {0} 位成员", [adminData.value.users.length]),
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
