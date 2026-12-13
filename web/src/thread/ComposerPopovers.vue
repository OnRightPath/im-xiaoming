<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import { AtSign, BookmarkPlus, Check, Loader2, Paperclip, RefreshCw, Shield, Star, Zap } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import UsageMenu from './UsageMenu.vue'
import SolarEffortSlider, { type EffortChoice } from '@/components/SolarEffortSlider.vue'
import type { Agent, ConfigOption, OptionChoice } from '@/kernel/types'
import { effortColorFor } from './composerEffort'

export type ComposerOpenMenu = null | 'agent' | 'model' | 'usage' | 'mobile-tools'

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
  effortChoices: EffortChoice[]
  currentEffortValue: string
  defaultEffortValue: string
  savingDefault: boolean
  modeChoices: OptionChoice[]
  currentModeValue: string
  currentAutoApprove: boolean
  probingAgent: boolean
  refreshPulse: boolean
  modelMenuLeft: number
  uploading: boolean
}>()

const emit = defineEmits<{
  close: []
  selectAgent: [agentId: string]
  selectModel: [model: string]
  toggleDefaultModel: [model: string]
  selectEffort: [value: string, opts: { autoClose?: boolean }]
  toggleDefaultEffort: [value: string]
  selectMode: [mode: string]
  toggleAutoApprove: []
  refreshModels: []
  triggerUpload: []
  openDraft: []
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

// Space native labels by their width, regardless of the provider's number of levels.
const effortSliderMinWidth = computed(() => {
  const widths = props.effortChoices.map((c) => {
    const base = Math.max(
      40,
      Array.from(c.label).reduce((width, char) => width + (/[^\u0000-\u00ff]/.test(char) ? 14 : 8.5), 18),
    )
    return props.defaultEffortValue && c.value === props.defaultEffortValue ? base + 14 : base
  })
  const gap = Math.max(56, ...widths.slice(1).map((width, i) =>
    widths[i]! * (i === 0 ? 1 : 0.5) + width * (i === widths.length - 2 ? 1 : 0.5) + 10,
  ))
  return Math.max(288, gap * Math.max(0, widths.length - 1) + 36)
})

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
    :style="isMobile ? undefined : { left: `${modelMenuLeft}px`, width: `min(${effortSliderMinWidth + 32}px, calc(100vw - 32px))` }"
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
    <div v-if="modelOption?.options?.length" class="menu-scroll">
      <div
        v-for="m in modelOption.options"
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

    <div v-if="effortChoices.length" class="effort-section">
      <div class="effort-head-row">
        <span class="popover-label effort-head">{{ tr("思考强度") }}</span>
        <div v-if="effortVisualChoice" class="effort-head-actions">
          <span class="effort-live-badge">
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

      <div class="effort-slider-scroll">
        <SolarEffortSlider
          :style="{ minWidth: `${effortSliderMinWidth}px` }"
          :choices="effortChoices"
          :model-value="currentEffortValue"
          :default-value="defaultEffortValue"
          @preview="(c) => { effortPreviewChoice = c }"
          @select="(val, opts) => emit('selectEffort', val, opts)"
        />
      </div>
    </div>
  </div>

  <UsageMenu
    v-if="openMenu === 'usage' || (isMobile && openMenu === 'mobile-tools')"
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
            <span>{{ tr("草稿") }}</span>
            <em v-if="scratchCount" class="mobile-tile-count mono">{{ scratchCount }}</em>
          </span>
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

    <div class="popover-label">{{ tr("工具审批") }}</div>
    <button type="button" class="popover-item approve-row" role="switch" :aria-checked="currentAutoApprove" @click="emit('toggleAutoApprove')">
      <Zap v-if="currentAutoApprove" :size="13" class="ic-ok" />
      <Shield v-else :size="13" class="ic-muted" />
      <div class="agent-opt-text">
        <div class="agent-opt-name">{{ currentAutoApprove ? tr("自动放行已开启") : tr("手动确认工具调用") }}</div>
        <div class="agent-opt-sub">{{ currentAutoApprove ? tr("文件修改与命令无需弹窗确认") : tr("高风险操作前等待你的审批") }}</div>
      </div>
      <span class="switch-pill" :class="{ on: currentAutoApprove }">
        <span class="switch-knob" />
      </span>
    </button>
    </template>
  </UsageMenu>
</template>

<style scoped>
.effort-slider-scroll {
  overflow-x: auto;
  padding-top: 4px;
}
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
.model-menu {
  width: min(calc(314px * var(--ui-scale)), calc(100vw - 32px));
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
  padding: 0;
}
.effort-live-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.effort-live-badge b {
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
    grid-template-columns: repeat(auto-fit, minmax(0, 1fr));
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
    max-height: min(460px, 60dvh);
    overflow-y: auto;
  }
  .menu-scroll {
    max-height: 28dvh;
  }
}
</style>
