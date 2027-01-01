<script setup lang="ts">
import { t as tr } from '@/i18n'
import {
  CheckCheck,
  GitCompare,
  RotateCcw,
  Scissors,
  Send,
} from 'lucide-vue-next'
import type { AnchorView } from '@/kernel/types'

defineProps<{
  anchors: AnchorView[]
  openCount: number
  resolvedCount: number
  focusedId: string
  pendingIds: string[]
  running: boolean
  hasInlineDiff: boolean
  showInlineDiff: boolean
  readOnly?: boolean
  canRollback?: boolean
}>()

const emit = defineEmits<{
  focus: [id: string]
  applyAll: []
  acceptAll: []
  toggleDiff: []
  rollback: []
}>()
</script>

<template>
  <div v-if="anchors.length || hasInlineDiff" class="exec-dock-shell" @pointerdown.stop>
    <div class="dock-glass-veil" aria-hidden="true">
      <span class="veil-tint" />
    </div>

    <div class="exec-dock-wrap">
      <!-- Compact Symbolic Red-Pen Batch & Verification Dock (only rendered when annotations or inline diff exist) -->
      <div class="exec-dock">
        <div v-if="anchors.length" class="dock-pins">
          <button
            v-for="(a, idx) in anchors"
            :key="a.id"
            type="button"
            class="pin-dot"
            :class="{
              resolved: a.status === 'resolved',
              delete: a.status === 'open' && a.intent === 'delete',
              pulsing: running && pendingIds.includes(a.id),
              focused: a.id === focusedId,
            }"
            :title="a.note || a.quote"
            @click="emit('focus', a.id === focusedId ? '' : a.id)"
          >
            <Scissors v-if="a.status === 'open' && a.intent === 'delete'" :size="10.5" />
            <span>{{ a.status === 'resolved' ? `✓${idx + 1}` : idx + 1 }}</span>
          </button>
        </div>

        <div class="dock-ops">
          <button
            v-if="hasInlineDiff"
            type="button"
            class="dock-icon-btn"
            :class="{ active: showInlineDiff }"
            :title="showInlineDiff ? tr('隐藏原位红绿对比') : tr('显示原位红绿对比')"
            @click="emit('toggleDiff')"
          >
            <GitCompare :size="14" />
          </button>

          <button
            v-if="canRollback && !readOnly"
            type="button"
            class="dock-icon-btn warn"
            :disabled="running"
            :title="tr('↶ 撤回本文件在本轮的改动')"
            @click="emit('rollback')"
          >
            <RotateCcw :size="14" />
          </button>

          <button
            v-if="openCount > 0 && !readOnly"
            type="button"
            class="dock-act primary"
            :disabled="running"
            :title="tr('将全部红笔批注发给 Agent 执行 (⌘+Enter)')"
            @click="emit('applyAll')"
          >
            <Send :size="12.5" />
            <span>{{ openCount }}</span>
          </button>

          <button
            v-if="resolvedCount > 0 && !readOnly"
            type="button"
            class="dock-act ok"
            :title="tr('✓ 全部验收并清除绿标')"
            @click="emit('acceptAll')"
          >
            <CheckCheck :size="13.5" />
            <span>{{ resolvedCount }}</span>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.exec-dock-shell {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 35;
  pointer-events: none;
  display: flex;
  justify-content: center;
  padding-bottom: calc(14px + var(--safe-bottom));
}
.dock-glass-veil {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(56px + var(--safe-bottom));
  pointer-events: none;
  overflow: hidden;
}
.dock-glass-veil .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
  background: var(--glass-edge-bottom-tint);
  -webkit-mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.42) 52%, transparent 100%);
  mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.42) 52%, transparent 100%);
}
.exec-dock-wrap {
  position: relative;
  z-index: 2;
  max-width: calc(100% - 28px);
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  pointer-events: auto;
}
.exec-dock {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 7px;
  border-radius: var(--radius-pill);
  background: var(--glass-composer-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-composer-rim-top) var(--glass-composer-rim-side) var(--glass-composer-rim-bottom);
  box-shadow: var(--glass-composer-shadow);
  backdrop-filter: var(--glass-composer-blur);
  -webkit-backdrop-filter: var(--glass-composer-blur);
}
.dock-pins {
  display: flex;
  align-items: center;
  gap: 4px;
  overflow-x: auto;
  max-width: 44vw;
  scrollbar-width: none;
}
.dock-pins::-webkit-scrollbar {
  display: none;
}
.pin-dot {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 25px;
  min-width: 25px;
  padding: 0 7px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 700;
  background: var(--warn-soft);
  color: var(--warn);
  white-space: nowrap;
  transition: transform 140ms var(--ease-out), filter 140ms var(--ease-out);
}
.pin-dot.delete {
  background: var(--danger-soft);
  color: var(--danger);
}
.pin-dot.resolved {
  background: var(--success-soft);
  color: var(--success);
}
.pin-dot.pulsing::after {
  content: '';
  position: absolute;
  inset: -4px;
  border-radius: inherit;
  border: 2px solid color-mix(in srgb, var(--accent-color) 55%, transparent);
  pointer-events: none;
  animation: anchorPulse 1.1s ease-in-out infinite;
}
.pin-dot.focused {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}
.dock-ops {
  display: flex;
  align-items: center;
  gap: 4px;
}
.dock-icon-btn {
  width: 28px;
  height: 28px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.dock-icon-btn:hover,
.dock-icon-btn.active {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}
.dock-icon-btn.warn:hover {
  background: var(--warn-soft);
  color: var(--warn);
}
.dock-act {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 11px;
  border-radius: var(--radius-pill);
  font-size: 12px;
  font-weight: 600;
  color: #ffffff;
  transition: filter 140ms var(--ease-out), transform 140ms var(--ease-recoil);
}
.dock-act:hover:not(:disabled) {
  filter: brightness(1.06);
}
.dock-act.primary {
  background: linear-gradient(180deg, color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%, var(--accent-solid) 100%);
  border: 1px solid var(--accent-solid-border);
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 2px 8px -2px color-mix(in srgb, var(--accent-solid) 48%, transparent);
}
.dock-act.ok {
  background: linear-gradient(180deg, color-mix(in srgb, var(--success-solid) 88%, #ffffff) 0%, var(--success-solid) 100%);
  border: 1px solid color-mix(in srgb, var(--success-solid) 74%, #000000);
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 2px 8px -2px color-mix(in srgb, var(--success-solid) 46%, transparent);
}
.dock-act:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
@keyframes anchorPulse {
  0% {
    transform: scale(0.86);
    opacity: 0.78;
  }
  65%, 100% {
    transform: scale(1.22);
    opacity: 0;
  }
}
</style>
