<script setup lang="ts">
import { t as tr } from '@/i18n'
import { ref } from 'vue'
import { KeyRound, SlidersHorizontal, Users } from 'lucide-vue-next'
import type { User } from '@/kernel/types'
import { handleEnterKey } from '@/utils/imeGuard'
import GlassSwitch from './GlassSwitch.vue'

defineProps<{
  users: User[]
  currentUsername?: string
  busyUserId?: number | null
}>()

const emit = defineEmits<{
  toggleDisabled: [user: User]
  resetPassword: [user: User, password: string]
  updateQuota: [user: User, quotaLimitDay: number]
}>()

const activeEditor = ref<{ userId: number; mode: 'password' | 'quota' } | null>(null)
const passwordDraft = ref('')
const quotaDraft = ref<number>(5)

function toggleEditor(u: User, mode: 'password' | 'quota') {
  if (activeEditor.value?.userId === u.id && activeEditor.value?.mode === mode) {
    activeEditor.value = null
    return
  }
  activeEditor.value = { userId: u.id, mode }
  if (mode === 'password') {
    passwordDraft.value = ''
  } else {
    quotaDraft.value = u.quotaLimitDay || 0
  }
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
              <div class="set-row-sub mono"> {{ tr("每日额度") }} {{ u.quotaLimitDay > 0 ? `$${u.quotaLimitDay}` : tr("不限额") }} · {{ u.workspaceRoot }}
              </div>
            </div>
          </div>

          <div class="set-row-ops">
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

@media (max-width: 640px) {
  .user-inline-bar {
    flex-wrap: wrap;
  }
}
</style>
