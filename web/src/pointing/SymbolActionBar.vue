<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, ref, watch } from 'vue'
import {
  AlignCenter,
  BookmarkPlus,
  Maximize2,
  Minimize2,
  MoveHorizontal,
  Palette,
  PenLine,
  Scissors,
  Send,
  Sparkles,
  Type,
  X,
  Zap,
} from 'lucide-vue-next'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { POPOVER_CLICK_GUARD_MS } from '@/utils/selectionCapture'
import type { PointIntent, PointPick, SymbolAction, SymbolGlyph } from './types'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'

const props = defineProps<{
  pick: PointPick | null
  busy?: boolean
  readOnly?: boolean
}>()

const emit = defineEmits<{
  close: []
  commit: [payload: { intent: PointIntent; note: string; applyNow?: boolean }]
  directDelete: []
  sendWhiteboard: []
  saveScratch: []
}>()

const TOP_CLEARANCE = 104
const expanded = ref(false)
const note = ref('')
const openedAt = ref(0)
const barEl = ref<HTMLElement | null>(null)
const inputEl = ref<HTMLInputElement | null>(null)

watch(
  barEl,
  (el, _prev, onCleanup) => {
    if (!el) return
    const unregisterShortcuts = [
      registerCommand('note.add', () => submitNote(false), el),
      registerCommand('note.apply', () => submitNote(true), el),
    ]
    onCleanup(() => unregisterShortcuts.forEach((unregister) => unregister()))
  },
  { flush: 'sync' },
)

watch(
  () => props.pick,
  (next) => {
    expanded.value = false
    note.value = ''
    if (next) openedAt.value = Date.now()
  },
  { immediate: true },
)

function guardClick(action: () => void) {
  if (Date.now() - openedAt.value < POPOVER_CLICK_GUARD_MS) return
  action()
}

const placeBelow = computed(() => {
  const p = props.pick
  if (!p) return false
  return p.rect.y - 10 < TOP_CLEARANCE && typeof p.rect.bottom === 'number'
})

const posStyle = computed(() => {
  const p = props.pick
  if (!p) return {}
  const maxW = typeof window !== 'undefined' ? window.innerWidth : 1200
  const maxH = typeof window !== 'undefined' ? window.innerHeight : 800
  const half = expanded.value ? 195 : 175
  const top = placeBelow.value && typeof p.rect.bottom === 'number'
    ? Math.max(TOP_CLEARANCE, Math.min(maxH - 56, p.rect.bottom))
    : Math.max(62, p.rect.y - 10)
  return {
    left: `${Math.max(half + 12, Math.min(maxW - half - 12, p.rect.x))}px`,
    top: `${top}px`,
  }
})

const previewLabel = computed(() => {
  const t = props.pick?.target
  if (!t) return ''
  if (t.kind === 'dom') return t.css
  if (t.kind === 'text') return t.quote.replace(/\s+/g, ' ').slice(0, 68)
  return tr("选中区域")
})

function glyphIcon(g: SymbolGlyph) {
  switch (g) {
    case 'cut':
      return Scissors
    case 'zap-cut':
      return Zap
    case 'shrink':
      return Minimize2
    case 'expand':
      return Maximize2
    case 'pen':
      return PenLine
    case 'whiteboard':
      return Sparkles
    case 'pin':
      return BookmarkPlus
    case 'font-up':
      return Type
    case 'spacing':
      return MoveHorizontal
    case 'palette':
      return Palette
    case 'align':
      return AlignCenter
  }
}

function openInput() {
  if (props.readOnly) return
  expanded.value = true
  void nextTick(() => inputEl.value?.focus())
}

function submitSymbol(action: SymbolAction) {
  if (props.readOnly) return
  emit('commit', { intent: action.intent, note: action.prompt })
}

function submitNote(applyNow = false) {
  if (props.readOnly) return
  const text = note.value.trim()
  if (!text) return
  emit('commit', { intent: 'edit', note: text, applyNow })
}

function onNoteKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Escape') {
    emit('close')
    return
  }
  runLocalShortcut(e, 'note')
}
</script>

<template>
  <Teleport to="body">
    <div
      v-if="pick"
      ref="barEl"
      class="sym-bar"
      :class="{ expanded, below: placeBelow }"
      :style="posStyle"
      @pointerdown.stop
      @mousedown.stop
    >
      <template v-if="!expanded || readOnly">
        <template v-if="!readOnly">
          <!-- ✂ 标删（红色删除线，交 AI 处理） -->
          <button
            type="button"
            class="sym-btn danger"
            :title="tr('✂ 标删（压红删除线，随批注交 AI 清理）')"
            :aria-label="tr('标删')"
            :disabled="busy"
            @click="guardClick(() => emit('commit', { intent: 'delete', note: tr('删除此处') }))"
          >
            <Scissors :size="14" />
          </button>

          <!-- ⚡✂ 免 AI 0.1s 直删 -->
          <button
            v-if="pick.canDirectDelete"
            type="button"
            class="sym-btn ok"
            :title="tr('⚡ 直删（不唤醒 AI，0.1 秒直接删掉此段）')"
            :aria-label="tr('直删')"
            :disabled="busy"
            @click="guardClick(() => emit('directDelete'))"
          >
            <Zap :size="14" />
          </button>

          <span v-if="pick.symbolActions?.length" class="sym-sep" aria-hidden="true" />

          <!-- 各 Surface 自带的约定俗成符号（→← 精简 / ←→ 展开 / A↑ / ↔ / 🎨 / ≡） -->
          <button
            v-for="act in pick.symbolActions || []"
            :key="act.id"
            type="button"
            class="sym-btn"
            :title="act.tooltip"
            :aria-label="act.tooltip"
            :disabled="busy"
            @click="guardClick(() => submitSymbol(act))"
          >
            <component :is="glyphIcon(act.glyph)" :size="14" />
          </button>

          <span class="sym-sep" aria-hidden="true" />

          <!-- ✎ 定制批注 -->
          <button
            type="button"
            class="sym-btn accent"
            :title="tr('✎ 写一句定制修改批注')"
            :aria-label="tr('批注')"
            :disabled="busy"
            @click="guardClick(openInput)"
          >
            <PenLine :size="13.5" />
          </button>
        </template>

        <!-- ✦ 不明白 → 送白板讲透 -->
        <button
          v-if="pick.target.kind === 'text'"
          type="button"
          class="sym-btn"
          :title="tr('✦ 不明白？送白板边讲边画')"
          :aria-label="tr('白板讲解')"
          @click="guardClick(() => emit('sendWhiteboard'))"
        >
          <Sparkles :size="13.5" />
        </button>

        <!-- 📌 灵感 → 零打断丢随记 -->
        <button
          type="button"
          class="sym-btn"
          :title="tr('存入随记')"
          :aria-label="tr('存入随记')"
          @click="guardClick(() => emit('saveScratch'))"
        >
          <BookmarkPlus :size="13.5" />
        </button>

        <button type="button" class="sym-close" :title="tr('关闭')" :aria-label="tr('关闭')" @click="emit('close')">
          <X :size="12" />
        </button>
      </template>

      <div v-else class="sym-note-box">
        <div class="sym-quote mono">{{ previewLabel }}</div>
        <div class="sym-row">
          <input
            ref="inputEl"
            v-model="note"
            class="sym-input"
            :placeholder="tr('简述改法（Enter 挂批，⌘+Enter 立刻改）…')"
            @keydown="onNoteKeydown"
          />
          <button
            type="button"
            class="sym-btn"
            :title="tr('挂入红笔待改队列 (Enter)')"
            :disabled="!note.trim() || busy"
            @click="submitNote(false)"
          >
            <PenLine :size="13" />
          </button>
          <button
            type="button"
            class="sym-btn accent"
            :title="tr('立刻发给 AI 修改 (⌘+Enter)')"
            :disabled="!note.trim() || busy"
            @click="submitNote(true)"
          >
            <Send :size="12.5" />
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.sym-bar {
  position: fixed;
  translate: -50% -100%;
  z-index: 95;
  display: flex;
  align-items: center;
  gap: 3px;
  padding: 4px 5px;
  border-radius: var(--radius-pill);
  background: var(--glass-bg-dialog);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-lg);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  animation: popIn 130ms var(--ease-out);
}
.sym-bar.below {
  translate: -50% 0;
}
.sym-bar.expanded {
  border-radius: var(--radius-md);
  padding: 9px 11px;
  width: min(390px, calc(100vw - 24px));
}
.sym-sep {
  width: 1px;
  height: 15px;
  background: var(--glass-border-strong);
  margin: 0 2px;
}
.sym-btn {
  width: 28px;
  height: 28px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  transition: background 120ms var(--ease-out), color 120ms var(--ease-out), filter 120ms var(--ease-out);
}
.sym-btn:hover:not(:disabled) {
  background: var(--accent-soft);
  color: var(--accent-color);
}
.sym-btn.danger {
  color: var(--danger);
}
.sym-btn.danger:hover:not(:disabled) {
  background: var(--danger-soft);
}
.sym-btn.ok {
  color: var(--success);
}
.sym-btn.ok:hover:not(:disabled) {
  background: var(--success-soft);
}
.sym-btn.accent {
  background: linear-gradient(180deg, color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%, var(--accent-solid) 100%);
  color: #ffffff;
  box-shadow: inset 0 1px 0 var(--accent-solid-highlight);
}
.sym-btn.accent:hover:not(:disabled) {
  filter: brightness(1.06);
  color: #ffffff;
}
.sym-btn:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}
.sym-close {
  width: 24px;
  height: 24px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ink-muted);
}
.sym-close:hover {
  background: var(--bg-hover);
  color: var(--ink-primary);
}
.sym-note-box {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sym-quote {
  font-size: 11.5px;
  color: var(--ink-muted);
  border-left: 2.5px solid var(--accent-color);
  padding-left: 7px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sym-row {
  display: flex;
  align-items: center;
  gap: 6px;
}
.sym-input {
  flex: 1;
  min-width: 0;
  height: 30px;
  padding: 0 9px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-subtle);
  color: var(--ink-primary);
  font-size: 12.5px;
  outline: none;
}
.sym-input:focus {
  border-color: var(--accent-color);
}
@media (max-width: 768px) {
  .sym-btn {
    width: 34px;
    height: 34px;
  }
  .sym-input {
    height: 36px;
    font-size: 16px;
  }
}
</style>
