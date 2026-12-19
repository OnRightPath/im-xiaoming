<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import { AtSign, Brain, BookmarkPlus, Check, Loader2, Paperclip, RefreshCw, Shield, Star, Zap } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import UsageMenu from './UsageMenu.vue'
import SolarEffortSlider, { type EffortChoice } from '@/components/SolarEffortSlider.vue'
import type { Agent, ConfigOption, OptionChoice } from '@/kernel/types'
import { effortColorFor } from './composerEffort'

import type { PermissionProfile } from '@/utils/userPrefs'

const profiles = [
  { id: 'auto', name: '自动审批', detail: '自动允许本次工具请求，包括命令、删除和小明内置操作，立即生效' },
  { id: 'strict', name: '严格', detail: '逐次确认 Agent 的审批请求' },
  { id: 'daily', name: '日常', detail: '放行工作区内明确路径的读取和搜索' },
  { id: 'trusted', name: '信任', detail: '额外放行普通文件编辑，命令和删除仍需确认' },
] as const

export type ComposerOpenMenu = null | 'agent' | 'model' | 'usage' | 'quota' | 'mobile-tools'

const props = defineProps<{
  openMenu: ComposerOpenMenu
  isMobile: boolean
  isGroupThread: boolean
  groupMembers?: string[]
  scratchCount?: number
  agents: Agent[]
  currentAgent: Agent | null
  switchingAgent: boolean
  modelOption: ConfigOption | null
  currentModelValue: string
  defaultModelValue: string
  fastMode?: boolean | null
  effortChoices: EffortChoice[]
  currentEffortValue: string
  defaultEffortValue: string
  savingDefault: boolean
  modeChoices: OptionChoice[]
  currentModeValue: string
  currentApproval: PermissionProfile
  draftApproval: boolean
  probingAgent: boolean
  refreshPulse: boolean
  modelMenuStyle: Record<string, string>
  uploading: boolean
}>()

const emit = defineEmits<{
  close: []
  selectAgent: [agentId: string]
  selectModel: [model: string]
  toggleDefaultModel: [model: string]
  toggleFastMode: []
  selectEffort: [value: string, opts: { autoClose?: boolean }]
  toggleDefaultEffort: [value: string]
  selectMode: [mode: string]
  selectApproval: [profile: PermissionProfile]
  refreshModels: []
  triggerUpload: []
  openDraft: []
  practice: []
  triggerMention: []
  mentionMember: [agentId: string]
}>()

const groupMemberAgents = computed(() => {
  if (!props.isGroupThread || !props.groupMembers?.length) return []
  const byId = new Map(props.agents.map((a) => [a.id, a]))
  return props.groupMembers.map((id) => byId.get(id) || { id, name: id, backend: id })
})

const showMobileMentionTile = computed(
  () => props.agents.length > 1 && (!props.isGroupThread || groupMemberAgents.value.length === 0),
)

const modelQuery = ref('')
const visibleModels = computed(() => (props.modelOption?.options || []).filter(m =>
  (m.name + ' ' + m.value).toLowerCase().includes(modelQuery.value.trim().toLowerCase())))
const effortPreviewChoice = ref<EffortChoice | null>(null)

const effortActiveIndex = computed(() => {
  const idx = props.effortChoices.findIndex((o) => o.value === props.currentEffortValue)
  return idx >= 0 ? idx : 0
})

const effortVisualChoice = computed(
  () => effortPreviewChoice.value || props.effortChoices[effortActiveIndex.value] || props.effortChoices[0],
)

const isEffortVisualDefault = computed(
  () => Boolean(props.defaultEffortValue) && effortVisualChoice.value?.value === props.defaultEffortValue,
)
</script>

<template>
  <!-- Agent Popover (True Frosted Glass) -->
  <div
    v-if="!isGroupThread && currentAgent && openMenu === 'agent'"
    class="popover-menu composer-frosted-pop menu-up agent-menu"
  >
    <div class="popover-label">Coding Agent</div>
    <button
      v-for="ag in agents"
      :key="ag.id"
      type="button"
      class="popover-item agent-opt"
      :class="{ selected: ag.id === currentAgent.id }"
      :disabled="switchingAgent"
      @click="emit('selectAgent', ag.id)"
    >
      <AgentIcon :backend="ag.backend || ag.id" :name="ag.name" :size="17" />
      <div class="agent-opt-text">
        <div class="agent-opt-name">
          <span>{{ ag.name }}</span>
          <span v-if="ag.adminOnly" class="admin-tag">{{ tr("管理员") }}</span>
        </div>
        <div v-if="ag.specialty" class="agent-opt-sub">{{ ag.specialty }}</div>
      </div>
      <Check v-if="ag.id === currentAgent.id" :size="13" class="check-ic" />
    </button>
  </div>

  <!-- Model & Thinking Effort Popover (True Frosted Glass) -->
  <div
    v-if="!isGroupThread && currentAgent && openMenu === 'model'"
    class="popover-menu composer-frosted-pop menu-up model-menu"
    :style="modelMenuStyle"
  >
    <template v-if="isMobile && agents.length > 1">
      <div class="popover-label">Coding Agent</div>
      <div class="mobile-agent-chips">
        <button
          v-for="ag in agents"
          :key="ag.id"
          type="button"
          class="mobile-chip-btn"
          :class="{ selected: ag.id === currentAgent.id }"
          :disabled="switchingAgent"
          @click="emit('selectAgent', ag.id)"
        >
          <AgentIcon :backend="ag.backend || ag.id" :name="ag.name" :size="13" />
          <span>{{ ag.name }}</span>
        </button>
      </div>
      <div class="popover-sep" />
    </template>
    <div class="popover-head-row">
      <span class="popover-label">{{ tr("模型") }}</span>
      <button type="button" class="mini-refresh" :title="tr('重新获取模型列表')" @click="emit('refreshModels')">
        <RefreshCw :size="11" :class="{ spin: probingAgent, 'spin-once': refreshPulse && !probingAgent }" />
      </button>
    </div>
    <input v-if="(modelOption?.options?.length || 0) > 5" v-model="modelQuery" type="search" class="model-filter"
      :placeholder="tr('搜索模型')" @keydown.enter.prevent="visibleModels.length === 1 && emit('selectModel', visibleModels[0].value)" />
    <div v-if="modelOption?.options?.length" class="menu-scroll">
      <span v-if="!visibleModels.length" class="popover-label">{{ tr('无匹配模型') }}</span>
      <div
        v-for="m in visibleModels"
        :key="m.value"
        class="model-option-row"
        :class="{
          selected: m.value === currentModelValue,
          'is-default': Boolean(defaultModelValue) && m.value === defaultModelValue,
        }"
      >
        <button
          type="button"
          class="popover-item model-pick-btn"
          :class="{ selected: m.value === currentModelValue }"
          @click="emit('selectModel', m.value)"
        >
          <span class="item-grow">{{ m.name }}</span>
          <Check v-if="m.value === currentModelValue" :size="13" class="check-ic" />
        </button>
        <button
          type="button"
          class="default-star-btn model-star-btn"
          :class="{ active: Boolean(defaultModelValue) && m.value === defaultModelValue }"
          :disabled="savingDefault"
          :aria-pressed="Boolean(defaultModelValue) && m.value === defaultModelValue"
          :aria-label="Boolean(defaultModelValue) && m.value === defaultModelValue ? tr('取消默认模型 {0}', [m.name]) : tr('将 {0} 设为默认模型', [m.name])"
          :title="Boolean(defaultModelValue) && m.value === defaultModelValue ? tr('取消默认模型') : tr('设为默认模型')"
          @click.stop="emit('toggleDefaultModel', m.value)"
        >
          <Star
            :size="13"
            :fill="Boolean(defaultModelValue) && m.value === defaultModelValue ? 'currentColor' : 'none'"
            :stroke-width="1.8"
          />
        </button>
      </div>
    </div>
    <div v-else class="model-empty">
      <span>{{ probingAgent ? tr("正在探测可用模型…") : tr("当前 Agent 未返回模型列表") }}</span>
      <button v-if="!probingAgent" type="button" class="popover-item" @click="emit('refreshModels')">
        <RefreshCw :size="12" />
        <span>{{ tr("重新探测") }}</span>
      </button>
    </div>

    <button
      v-if="fastMode != null"
      type="button"
      class="popover-item fast-mode"
      role="switch"
      :aria-checked="fastMode"
      @click="emit('toggleFastMode')"
    >
      <Zap :size="14" class="ic-muted" :fill="fastMode ? 'currentColor' : 'none'" aria-hidden="true" />
      <span>{{ tr('高速模式') }}</span>
      <small class="item-grow">{{ tr('用量增加') }}</small>
      <span class="switch-pill" :class="{ on: fastMode }" aria-hidden="true">
        <span class="switch-knob" />
      </span>
    </button>
    <div v-if="effortChoices.length" class="effort-section">
      <div class="effort-head-row">
        <span class="popover-label effort-head">{{ tr("思考强度") }}</span>
        <div v-if="effortVisualChoice" class="effort-head-actions">
          <span class="effort-live-badge" :title="effortVisualChoice.label">
            <b :style="{ color: effortColorFor(effortVisualChoice.value) }">{{ effortVisualChoice.label }}</b>
          </span>
          <button
            type="button"
            class="default-star-btn effort-star-btn"
            :class="{ active: isEffortVisualDefault }"
            :disabled="savingDefault"
            :aria-pressed="isEffortVisualDefault"
            :aria-label="isEffortVisualDefault ? tr('取消默认思考强度 {0}', [effortVisualChoice.label]) : tr('将 {0} 设为默认思考强度', [effortVisualChoice.label])"
            :title="isEffortVisualDefault ? tr('取消默认思考强度') : tr('设为默认思考强度')"
            @click.stop="emit('toggleDefaultEffort', effortVisualChoice.value)"
          >
            <Star
              :size="13"
              :fill="isEffortVisualDefault ? 'currentColor' : 'none'"
              :stroke-width="1.8"
            />
          </button>
        </div>
      </div>

      <div class="effort-quick">
        <button v-for="choice in effortChoices" :key="choice.value" type="button" :aria-pressed="choice.value === currentEffortValue"
          @click="emit('selectEffort', choice.value, { autoClose: true })">{{ choice.label }}</button>
      </div>
      <SolarEffortSlider
        :choices="effortChoices"
        :compact="isMobile"
        :model-value="currentEffortValue"
        :default-value="defaultEffortValue"
        @preview="(c) => { effortPreviewChoice = c }"
        @select="(val, opts) => emit('selectEffort', val, opts)"
      />
    </div>
  </div>

  <UsageMenu
    v-if="openMenu === 'quota' || openMenu === 'usage' || (isMobile && openMenu === 'mobile-tools')"
    :key="openMenu" :quota="openMenu === 'quota'"
    :class="{ 'composer-frosted-pop mobile-tools-menu': isMobile && openMenu === 'mobile-tools' }"
    :agent="currentAgent"
    :model="currentModelValue"
    :mobile="isMobile && openMenu === 'mobile-tools'"
    @upload="emit('triggerUpload')"
    @close="emit('close')"
    @keydown.stop.esc="emit('close')"
  >
    <template #top>
      <div class="mobile-actions-grid">
        <button
          type="button"
          class="mobile-act-tile"
          :disabled="uploading"
          @click="emit('triggerUpload')"
        >
          <Loader2 v-if="uploading" :size="15" class="spin" />
          <Paperclip v-else :size="15" />
          <span>{{ tr("上传文件") }}</span>
        </button>

        <button
          type="button"
          class="mobile-act-tile mobile-draft-tile"
          @click="emit('openDraft')"
        >
          <BookmarkPlus :size="15" />
          <span class="mobile-tile-label">
            <span>{{ tr("插入随记") }}</span>
            <em v-if="scratchCount" class="mobile-tile-count mono">{{ scratchCount }}</em>
          </span>
        </button>

        <button type="button" v-if="!isGroupThread" class="mobile-act-tile" @click="emit('practice')">
          <Brain :size="15" /><span>{{ tr('学习练习') }}</span>
        </button>
        <button
          v-if="showMobileMentionTile"
          type="button"
          class="mobile-act-tile"
          @click="emit('triggerMention')"
        >
          <AtSign :size="15" />
          <span>{{ tr("协作点名") }}</span>
        </button>
      </div>

      <template v-if="groupMemberAgents.length">
        <div class="popover-sep" />
        <div class="popover-label">{{ tr("提及群成员") }}</div>
        <div class="mobile-agent-chips">
          <button
            v-for="ag in groupMemberAgents"
            :key="ag.id"
            type="button"
            class="mobile-chip-btn mobile-member-chip"
            @click="emit('mentionMember', ag.id)"
          >
            <AgentIcon :backend="ag.backend || ag.id" :name="ag.name" :size="13" />
            <span>{{ ag.name }}</span>
          </button>
        </div>
      </template>
    </template>

    <template #default>
    <template v-if="modeChoices.length">
      <div class="popover-label">{{ tr("执行模式") }}</div>
      <button
        v-for="m in modeChoices"
        :key="m.value"
        type="button"
        class="popover-item"
        :class="{ selected: m.value === currentModeValue }"
        @click="emit('selectMode', m.value)"
      >
        <span class="item-grow">{{ m.name }}</span>
        <Check v-if="m.value === currentModeValue" :size="13" class="check-ic" />
      </button>
      <div class="popover-sep" />
    </template>

    <div class="popover-label">{{ draftApproval ? tr("本工作区新对话审批") : tr("本对话审批") }}</div>
    <button v-for="profile in profiles" :key="profile.id" type="button"
      class="popover-item approve-row" :aria-pressed="profile.id === currentApproval"
      @click="emit('selectApproval', profile.id)">
      <Shield :size="13" class="ic-muted" />
      <div class="agent-opt-text">
        <div class="agent-opt-name">{{ tr(profile.name) }}</div>
        <div class="agent-opt-sub">{{ tr(profile.detail) }}</div>
      </div>
      <Check v-if="profile.id === currentApproval" :size="13" class="check-ic" />
    </button>
    </template>
  </UsageMenu>
</template>

<style scoped>
.composer-frosted-pop {
  background: var(--glass-popover-frosted-bg);
  background-clip: padding-box;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-popover-frosted-shadow);
  backdrop-filter: var(--glass-blur-popover);
  -webkit-backdrop-filter: var(--glass-blur-popover);
  z-index: 60;
}

.menu-up {
  position: absolute;
  bottom: calc(100% + 8px);
  left: 0;
}
.menu-right {
  left: auto;
  right: 0;
}
.agent-menu {
  width: min(calc(302px * var(--ui-scale)), calc(100vw - 32px));
}
.fast-mode small {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  text-align: start;
}
.fast-mode[aria-checked="true"] .ic-muted {
  color: var(--accent-color);
}
.fast-mode .switch-pill.on {
  background: var(--accent-color);
}
.model-menu {
  --model-width: min(100%, calc(344px * var(--ui-scale, 1)), calc(100vw - 32px));
  width: var(--model-width);
  left: clamp(0px, var(--model-anchor, 0px), 100% - var(--model-width));
  max-height: min(70dvh, var(--model-space, 70dvh));
  display: flex;
  flex-direction: column;
  overflow-y: auto;
}
.model-menu > :not(.menu-scroll) {
  flex-shrink: 0;
}
.model-menu .menu-scroll {
  min-height: min(var(--ui-menu-item-h, 36px), 20dvh);
}
.model-option-row {
  display: flex;
  align-items: center;
  gap: 2px;
  border-radius: var(--radius-sm);
  transition: background 140ms var(--ease-out);
}
.model-option-row:hover {
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
}
.model-option-row.selected {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  box-shadow: inset 0 1px 0 color-mix(in srgb, var(--glass-light-specular) 42%, transparent);
}
.model-pick-btn {
  flex: 1;
  min-width: 0;
  width: auto;
  background: transparent;
  box-shadow: none;
}
.model-pick-btn:hover,
.model-pick-btn.selected {
  background: transparent;
  box-shadow: none;
}
.default-star-btn {
  width: calc(32px * var(--ui-scale));
  height: calc(32px * var(--ui-scale));
  margin-right: 3px;
  border-radius: var(--radius-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.44;
  transition:
    opacity 140ms var(--ease-out),
    color 140ms var(--ease-out),
    background 140ms var(--ease-out),
    transform 140ms var(--ease-tactile);
}
.model-option-row.selected .model-star-btn {
  opacity: 0.72;
}
.model-option-row:hover .model-star-btn,
.default-star-btn:hover,
.default-star-btn:focus-visible {
  opacity: 1;
}
.default-star-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--default-star-color, #d98a18) 14%, transparent);
  color: var(--default-star-color, #d98a18);
}
.default-star-btn.active {
  opacity: 1;
  color: var(--default-star-color, #d98a18);
}
.default-star-btn:active:not(:disabled) {
  transform: scale(0.9);
}
.default-star-btn:disabled {
  opacity: 0.45;
  cursor: default;
}
.effort-head-actions {
  min-width: 0;
  display: inline-flex;
  align-items: center;
  gap: 5px;
}
.effort-star-btn {
  width: calc(28px * var(--ui-scale));
  height: calc(28px * var(--ui-scale));
  margin-right: 0;
  opacity: 0.82;
}
.effort-section {
  margin-top: 6px;
  padding: 9px 6px 5px;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 68%, transparent);
  flex-shrink: 0;
}
.effort-head-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 3px 4px;
}
.effort-head {
  flex-shrink: 0;
  padding: 0;
}
.effort-live-badge {
  min-width: 0;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.effort-live-badge b {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 650;
  color: var(--effort-color-mid);
  transition: color 180ms var(--ease-out);
}
.menu-scroll {
  max-height: 264px;
  overflow-y: auto;
}
.popover-head-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding-right: 4px;
}
.mini-refresh {
  width: calc(28px * var(--ui-scale));
  height: calc(28px * var(--ui-scale));
  border-radius: var(--radius-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.mini-refresh:hover {
  background: var(--bg-hover);
  color: var(--accent-color);
}
.model-empty {
  padding: 8px 10px;
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.agent-opt {
  align-items: center;
  padding: 8px 10px;
}
.agent-opt-text {
  flex: 1;
  min-width: 0;
}
.agent-opt-name {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--ui-font-menu);
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  line-height: 1.35;
}
.admin-tag {
  font-size: var(--ui-font-meta);
  font-weight: 500;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color) 26%, transparent);
  padding: 1px 7px;
  border-radius: var(--radius-pill);
  line-height: 1.4;
}
.agent-opt-sub {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  margin-top: 2px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.item-grow {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.check-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.spin {
  animation: spin 1s linear infinite;
}
.spin-once {
  animation: spin 480ms var(--ease-tactile);
}
@keyframes spin {
  to { transform: rotate(360deg); }
}
.fast-mode,
.approve-row {
  padding: 7px 9px;
}
.ic-ok {
  color: var(--success);
  flex-shrink: 0;
}
.ic-muted {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.switch-pill {
  width: calc(34px * var(--ui-scale));
  height: calc(20px * var(--ui-scale));
  border-radius: 99px;
  background: var(--glass-border-strong);
  padding: 2px;
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  transition: background 150ms var(--ease-out);
}
.switch-pill.on {
  background: var(--success);
}
.switch-knob {
  width: calc(16px * var(--ui-scale));
  height: calc(16px * var(--ui-scale));
  border-radius: 50%;
  background: #ffffff;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.25);
  transition: transform 150ms var(--ease-out);
}
.switch-pill.on .switch-knob {
  transform: translateX(calc(14px * var(--ui-scale)));
}

@media (max-width: 768px), (hover: none) {
  .model-star-btn {
    width: calc(36px * var(--ui-scale));
    height: calc(36px * var(--ui-scale));
    opacity: 0.62;
  }
  .effort-star-btn {
    width: calc(32px * var(--ui-scale));
    height: calc(32px * var(--ui-scale));
    opacity: 0.85;
  }
  .default-star-btn.active {
    opacity: 1;
  }
}

@media (max-width: 768px) {
  .mobile-actions-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 76px), 1fr));
    gap: 7px;
  }
  .mobile-act-tile {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 5px;
    min-height: calc(58px * var(--ui-scale));
    padding: 8px 6px;
    border-radius: 12px;
    font-size: var(--ui-font-control);
    font-weight: 500;
    color: var(--vibrancy-text-primary, var(--ink-primary));
    background: color-mix(in srgb, var(--glass-tint) 26%, transparent);
    border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
  }
  .mobile-act-tile:disabled {
    opacity: 0.4;
  }
  .mobile-tile-label {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }
  .mobile-tile-count {
    font-style: normal;
    font-size: var(--ui-font-meta);
    font-weight: 600;
    line-height: 1.35;
    padding: 0 5px;
    border-radius: 6px;
    color: var(--accent-color);
    background: var(--accent-soft);
  }
  .mobile-agent-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 7px;
    padding: 3px 2px 5px;
  }
  .mobile-chip-btn {
    max-width: 100%;
    overflow-wrap: anywhere;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: var(--ui-control-h-sm);
    padding: 0 12px;
    border-radius: var(--radius-pill);
    font-size: var(--ui-font-control);
    font-weight: 500;
    color: var(--vibrancy-text-primary, var(--ink-primary));
    background: color-mix(in srgb, var(--glass-tint) 28%, transparent);
    border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
  }
  .mobile-chip-btn.selected {
    color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 13%, transparent);
    border-color: color-mix(in srgb, var(--accent-color) 34%, transparent);
    font-weight: 600;
  }
  .menu-up,
  .menu-right,
  .agent-menu,
  .model-menu,
  .mobile-tools-menu {
    left: 0 !important;
    right: 0;
    width: auto;
    max-width: 100%;
    bottom: calc(100% + 8px);
  }
  .model-menu {
    /* The mobile composer already has at least 10px of side padding. */
    margin-inline: 6px;
    max-height: min(60dvh, var(--model-space, 60dvh));
  }
  .menu-scroll {
    max-height: 28dvh;
  }
}
.model-filter {width:100%;padding:8px;border-radius:10px;color:var(--ink-primary);background:var(--bg-hover);}
.effort-quick {display:flex;flex-wrap:wrap;gap:3px;}
.effort-quick button {flex:1;padding:6px;font-size:var(--ui-font-control);border-radius:10px;color:var(--ink-secondary);}
.effort-quick button[aria-pressed=true] {background:var(--accent-soft);color:var(--accent-color);}
@media (max-width: 380px) {
  .mobile-actions-grid:has(> :nth-child(4)) { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
