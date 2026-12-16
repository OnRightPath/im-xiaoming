<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import { Bot, KeyRound, SlidersHorizontal, Users } from 'lucide-vue-next'
import type { Agent, User } from '@/kernel/types'
import { handleEnterKey } from '@/utils/imeGuard'
import GlassSwitch from './GlassSwitch.vue'

const props = defineProps<{
  users: User[]
  agents?: Agent[]
  currentUsername?: string
  busyUserId?: number | null
}>()

const emit = defineEmits<{
  toggleDisabled: [user: User]
  resetPassword: [user: User, password: string]
  updateQuota: [user: User, quotaLimitDay: number]
  updatePermissions: [user: User, allowedAgents: string[], allowedModels: string[]]
}>()

const activeEditor = ref<{ userId: number; mode: 'password' | 'quota' | 'perms' } | null>(null)
const passwordDraft = ref('')
const quotaDraft = ref<number>(5)
const allowAllAgentsDraft = ref(true)
const selectedAgentsDraft = ref<string[]>([])
const allowedModelsDraft = ref('*')

const assignableAgents = computed(() =>
  (props.agents || []).filter((a) => !a.adminOnly),
)

function toggleEditor(u: User, mode: 'password' | 'quota' | 'perms') {
  if (activeEditor.value?.userId === u.id && activeEditor.value?.mode === mode) {
    activeEditor.value = null
    return
  }
  activeEditor.value = { userId: u.id, mode }
  if (mode === 'password') {
    passwordDraft.value = ''
  } else if (mode === 'quota') {
    quotaDraft.value = u.quotaLimitDay || 0
  } else {
    const curAgents = Array.isArray(u.allowedAgents) && u.allowedAgents.length ? u.allowedAgents : ['*']
    allowAllAgentsDraft.value = curAgents.includes('*')
    selectedAgentsDraft.value = allowAllAgentsDraft.value ? [] : [...curAgents]
    const curModels = Array.isArray(u.allowedModels) && u.allowedModels.length ? u.allowedModels : ['*']
    allowedModelsDraft.value = curModels.join(', ')
  }
}

function toggleAllowedAgent(id: string) {
  if (selectedAgentsDraft.value.includes(id)) {
    selectedAgentsDraft.value = selectedAgentsDraft.value.filter((x) => x !== id)
  } else {
    selectedAgentsDraft.value = [...selectedAgentsDraft.value, id]
  }
}

function submitPermissions(u: User) {
  const agents = allowAllAgentsDraft.value ? ['*'] : [...selectedAgentsDraft.value]
  if (!allowAllAgentsDraft.value && agents.length === 0) return
  const models = allowedModelsDraft.value
    .split(/[,，\n]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  emit('updatePermissions', u, agents, models.length ? models : ['*'])
  closeEditor()
}

function permSummary(u: User): string {
  if (u.role === 'admin') return tr('全部代理')
  const ag = u.allowedAgents || ['*']
  if (ag.includes('*')) return tr('全部代理')
  return tr('限定 {0} 个代理', [ag.length])
}

function closeEditor() {
  activeEditor.value = null
  passwordDraft.value = ''
}

function submitPassword(u: User) {
  if (passwordDraft.value.length < 6) return
  emit('resetPassword', u, passwordDraft.value)
  closeEditor()
}

function submitQuota(u: User) {
  const val = Number.isFinite(quotaDraft.value) && quotaDraft.value >= 0 ? quotaDraft.value : 0
  emit('updateQuota', u, val)
  closeEditor()
}

function avatarOf(u: User) {
  return (u.displayName || u.username || 'U').slice(0, 1).toUpperCase()
}

defineExpose({
  hasOpenInlineEditor: () => activeEditor.value !== null,
  closeInlineEditor: closeEditor,
})
</script>

<template>
  <div class="set-stack">
    <div v-if="users.length > 0" class="set-group">
      <div
        v-for="u in users"
        :key="u.id"
        class="user-item"
        :class="{ 'user-disabled': u.disabled }"
      >
        <div class="set-row">
          <div class="set-row-left">
            <span class="set-avatar sm" :class="{ muted: u.disabled }">{{ avatarOf(u) }}</span>
            <div class="set-row-body">
              <div class="set-row-title-line">
                <span class="set-row-title">{{ u.displayName }}</span>
                <span class="user-handle mono">@{{ u.username }}</span>
                <span class="set-tag" :class="{ accent: u.role === 'admin' }">
                  {{ u.role === 'admin' ? tr("管理员") : tr("成员") }}
                </span>
                <span v-if="u.disabled" class="set-tag danger">{{ tr("已禁用") }}</span>
              </div>
              <div class="set-row-sub mono"> {{ tr("每日额度") }} {{ u.quotaLimitDay > 0 ? `$${u.quotaLimitDay}` : tr("不限额") }} · {{ permSummary(u) }} · {{ u.workspaceRoot }}
              </div>
            </div>
          </div>

          <div class="set-row-ops">
            <button
              v-if="u.role !== 'admin'"
              type="button"
              class="icon-btn"
              :class="{ active: activeEditor?.userId === u.id && activeEditor?.mode === 'perms' }"
              :title="tr('分配可用代理与模型权限')"
              :aria-label="tr('编辑 {0} 代理权限', [u.username])"
              @click="toggleEditor(u, 'perms')"
            >
              <Bot :size="13.5" />
            </button>
            <button
              type="button"
              class="icon-btn"
              :class="{ active: activeEditor?.userId === u.id && activeEditor?.mode === 'quota' }"
              :title="tr('调整每日额度')"
              @click="toggleEditor(u, 'quota')"
            >
              <SlidersHorizontal :size="13.5" />
            </button>
            <button
              type="button"
              class="icon-btn"
              :class="{ active: activeEditor?.userId === u.id && activeEditor?.mode === 'password' }"
              :title="tr('重置密码')"
              @click="toggleEditor(u, 'password')"
            >
              <KeyRound :size="13.5" />
            </button>
            <GlassSwitch
              v-if="u.username !== currentUsername"
              :model-value="!u.disabled"
              :disabled="busyUserId === u.id"
              :label="tr('切换 {0} 启用状态', [u.username])"
              @update:model-value="emit('toggleDisabled', u)"
            />
          </div>
        </div>

        <!-- Inline Password Reset Strip -->
        <div
          v-if="activeEditor?.userId === u.id && activeEditor?.mode === 'password'"
          class="user-inline-bar"
        >
          <input
            v-model="passwordDraft"
            type="password"
            class="field"
            :placeholder="tr('为 @{0} 输入 6 位以上新密码', [u.username])"
            autocomplete="new-password"
            @keydown.enter="handleEnterKey($event, () => submitPassword(u), { prevent: true })"
            @keydown.esc.stop.prevent="closeEditor"
          />
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="busyUserId === u.id || passwordDraft.length < 6"
            @click="submitPassword(u)"
          > {{ tr("确认改密") }} </button>
          <button type="button" class="btn btn-ghost btn-sm" @click="closeEditor">{{ tr("取消") }}</button>
        </div>

        <!-- Inline Daily Quota Strip -->
        <div
          v-if="activeEditor?.userId === u.id && activeEditor?.mode === 'quota'"
          class="user-inline-bar"
        >
          <span class="quota-inline-lbl">{{ tr("每日额度 USD") }}</span>
          <input
            v-model.number="quotaDraft"
            type="number"
            min="0"
            step="1"
            class="field mono quota-inline-input"
            :placeholder="tr('0 表示不限额')"
            @keydown.enter="handleEnterKey($event, () => submitQuota(u), { prevent: true })"
            @keydown.esc.stop.prevent="closeEditor"
          />
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="busyUserId === u.id"
            @click="submitQuota(u)"
          > {{ tr("保存额度") }} </button>
          <button type="button" class="btn btn-ghost btn-sm" @click="closeEditor">{{ tr("取消") }}</button>
        </div>

        <!-- Inline Agent & Model Permissions Strip -->
        <div
          v-if="activeEditor?.userId === u.id && activeEditor?.mode === 'perms'"
          class="user-inline-bar user-perms-bar"
        >
          <div class="perms-row">
            <span class="quota-inline-lbl">{{ tr('可用代理') }}</span>
            <div class="set-seg-row">
              <button
                type="button"
                class="set-seg-chip"
                :class="{ active: allowAllAgentsDraft }"
                @click="allowAllAgentsDraft = true"
              >
                {{ tr('全部可用代理 (*)') }}
              </button>
              <button
                type="button"
                class="set-seg-chip"
                :class="{ active: !allowAllAgentsDraft }"
                @click="allowAllAgentsDraft = false"
              >
                {{ tr('指定代理') }}
              </button>
            </div>
          </div>
          <div v-if="!allowAllAgentsDraft" class="perms-agents-chips">
            <button
              v-for="ag in assignableAgents"
              :key="ag.id"
              type="button"
              class="set-seg-chip"
              :class="{ active: selectedAgentsDraft.includes(ag.id) }"
              @click="toggleAllowedAgent(ag.id)"
            >
              {{ ag.name }} ({{ ag.id }})
            </button>
          </div>
          <div class="perms-row">
            <span class="quota-inline-lbl">{{ tr('允许模型') }}</span>
            <input
              v-model="allowedModelsDraft"
              class="field mono perms-models-input"
              :placeholder="tr('* 表示不限，或逗号分隔如 claude-*, gpt-5*')"
              @keydown.esc.stop.prevent="closeEditor"
            />
            <button
              type="button"
              class="btn btn-primary btn-sm"
              :disabled="busyUserId === u.id || (!allowAllAgentsDraft && selectedAgentsDraft.length === 0)"
              @click="submitPermissions(u)"
            >
              {{ tr('保存权限') }}
            </button>
            <button type="button" class="btn btn-ghost btn-sm" @click="closeEditor">{{ tr('取消') }}</button>
          </div>
        </div>
      </div>
    </div>

    <div v-else class="set-empty">
      <Users :size="22" />
      <div class="set-empty-title">{{ tr("暂无家庭成员") }}</div>
      <div class="set-empty-sub">{{ tr("点击右上角添加家庭成员并分配独立工作区") }}</div>
    </div>
  </div>
</template>

<style scoped>
.user-item {
  position: relative;
}

.user-item + .user-item::before {
  content: '';
  position: absolute;
  top: 0;
  left: 16px;
  right: 16px;
  height: 1px;
  background: var(--mon-grid-line);
}

.user-disabled .set-row-left {
  opacity: 0.62;
}

.user-handle {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.user-inline-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0 16px 12px;
  padding: 9px 11px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}

.quota-inline-lbl {
  font-size: 12px;
  font-weight: 550;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
}

.quota-inline-input {
  max-width: 150px;
}

.user-perms-bar {
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
}

.perms-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.perms-agents-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.perms-models-input {
  flex: 1;
  min-width: 180px;
}

@media (max-width: 640px) {
  .user-inline-bar {
    flex-wrap: wrap;
  }
}
</style>
