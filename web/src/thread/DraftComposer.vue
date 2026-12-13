<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowDownLeft, ArrowRight, Bookmark, Check, ChevronLeft, Loader2, Plus } from 'lucide-vue-next'
import { t } from '@/i18n'
import type { ScratchView } from '@/kernel/types'
import { scratchText, useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { useAutoResizeTextarea } from '@/utils/useAutoResizeTextarea'

defineProps<{ hasChatText: boolean; stashing: boolean }>()
const emit = defineEmits<{ back: []; insert: [text: string]; stash: []; preview: [] }>()
const scratch = useScratchStore()
const stage = useStageStore()
const studio = useStudioStore()
const input = ref<HTMLTextAreaElement | null>(null)
const preview = ref(true)
const busy = ref<'save' | 'insert' | null>(null)
const text = computed(() => scratch.composerDraft)
const { applyNow, scheduleResize } = useAutoResizeTextarea(input, 168)
watch(text, value => {
  scheduleResize(value)
  if (!value) preview.value = true
})

const original = computed(() => scratch.openScratches.find(item => item.id === scratch.composerSourceId))
const unchanged = computed(() => !!original.value && text.value === scratchText(original.value))
const append = computed(() => !!text.value.trim() && !unchanged.value)

function focus() {
  input.value?.focus({ preventScroll: true })
}
function pick(item: ScratchView) {
  if (busy.value) return
  // Browsing another saved item may replace an untouched preview, never user edits.
  const keep = append.value
  scratch.composerDraft = keep ? text.value + '\n\n' + scratchText(item) : scratchText(item)
  scratch.composerSourceId = keep ? '' : item.id
  preview.value = false
  nextTick(() => {
    focus()
    input.value?.setSelectionRange(text.value.length, text.value.length)
  })
}

async function save() {
  const raw = text.value
  if (!raw.trim() || unchanged.value || busy.value) return
  busy.value = 'save'
  try {
    await scratch.addScratch({ content: raw, sourceKind: 'thread', sourceRef: studio.activeThreadId })
    if (text.value === raw) scratch.clearComposerDraft()
    focus()
  } catch {
    studio.setError(t('保存失败'))
  } finally {
    busy.value = null
  }
}

async function insert() {
  const raw = text.value
  if (!raw.trim() || busy.value) return
  busy.value = 'insert'
  try {
    // Only an explicit transfer of an unchanged saved item consumes that item.
    if (unchanged.value) await scratch.updateScratch(scratch.composerSourceId, { status: 'promoted' })
    if (text.value !== raw) return
    emit('insert', raw)
    scratch.clearComposerDraft()
  } catch {
    studio.setError(t('带回失败，请重试'))
  } finally {
    busy.value = null
  }
}

function back() {
  if (preview.value) {
    preview.value = false
    focus()
  } else if (!busy.value) {
    emit('back')
  }
}
function keydown(e: KeyboardEvent) {
  if (e.key !== 'Escape' || isImeComposingEvent(e)) return
  e.preventDefault()
  e.stopPropagation()
  back()
}
let unregister: (() => void) | undefined
onMounted(() => {
  applyNow(text.value)
  focus()
  unregister = registerNativeOverlayCloser(() => {
    if (stage.spokeOpen && !stage.companionOpen) return false
    back()
    return true
  })
})
onBeforeUnmount(() => unregister?.())
</script>

<template>
  <div class="draft-editor" @keydown="keydown">
    <Transition name="draft-fold" @before-enter="emit('preview')" @before-leave="emit('preview')">
      <div v-if="preview" class="draft-preview" role="region" :aria-label="t('草稿预览')">
        <div class="draft-clip">
          <header>
            <strong>{{ t('草稿预览') }}</strong>
            <button type="button" class="all-drafts" :disabled="!!busy" @click="preview = false; stage.openScratch()">
              {{ t('全部草稿') }}<ArrowRight :size="13" />
            </button>
          </header>
          <div class="draft-list">
            <button v-if="hasChatText" type="button" class="stash-chat" :disabled="stashing" @click="emit('stash')">
              <Plus :size="15" />{{ t('把当前输入存为草稿') }}
            </button>
            <button v-for="item in scratch.openScratches" :key="item.id" type="button"
              class="draft-row" :aria-pressed="unchanged && scratch.composerSourceId === item.id"
              :title="append ? t('追加到草稿末尾') : t('选入草稿输入框')" :disabled="!!busy" @click="pick(item)">
              <span><b v-if="item.title">{{ item.title }}</b><span>{{ item.content }}</span></span>
              <Plus v-if="append" :size="16" /><ArrowDownLeft v-else :size="16" />
            </button>
            <p v-if="!scratch.openCount">{{ t('还没有草稿') }}</p>
          </div>
        </div>
      </div>
    </Transition>
    <div class="draft-writing">
      <Bookmark :size="16" aria-hidden="true" />
      <textarea ref="input" v-model="scratch.composerDraft" class="draft-input" rows="2"
        :aria-label="t('草稿输入框')" :placeholder="t('写一条草稿…')" :readonly="busy === 'insert'" />
    </div>
    <div class="draft-actions">
      <button type="button" class="draft-back" :aria-label="t('返回对话')" :title="t('返回对话')"
        :disabled="!!busy" @click="emit('back')">
        <ChevronLeft :size="15" /><span>{{ t('对话') }}</span>
      </button>
      <span class="grow" />
      <slot />
      <button type="button" class="draft-insert" :disabled="!!busy || !text.trim()" @click="insert">
        {{ t('带回对话') }}
      </button>
      <button type="button" class="draft-save" :disabled="!!busy || !text.trim() || unchanged" @click="save">
        <Loader2 v-if="busy === 'save'" :size="14" class="spin" /><Check v-else :size="15" />
        {{ original && !unchanged ? t('另存') : t('保存') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.draft-editor {
  container: draft / inline-size;
  color: var(--vibrancy-text-primary);
  font-size: var(--ui-font-control);
}
.draft-writing, .draft-actions, header, button {
  display: flex;
  align-items: center;
}
.draft-writing {
  align-items: flex-start;
  gap: 8px;
  padding: 2px 4px 0;
  color: var(--accent-color);
}
.draft-writing svg { margin-top: 4px; flex: none; fill: var(--accent-soft); }
.draft-input {
  display: block;
  flex: 1;
  min-width: 0;
  max-height: min(168px, 24dvh);
  border: none;
  outline: none;
  background: transparent;
  resize: none;
  color: var(--vibrancy-text-primary);
  font: calc(15.5px * var(--ui-prose-scale))/1.58 var(--font-sans);
}
.draft-input::placeholder { color: var(--ink-secondary); opacity: 1; }
.draft-actions { gap: 6px; padding-top: 8px; }
.grow { flex: 1; }
button {
  min-height: var(--ui-control-h-sm);
  justify-content: center;
  gap: 5px;
  padding: 0 11px;
  color: var(--ink-secondary);
  font-size: var(--ui-font-control);
  font-weight: 500;
  line-height: 1.4;
  white-space: nowrap;
  border-radius: 14px;
  transition: background 150ms var(--ease-out), transform 160ms var(--ease-tactile);
}
button:hover:not(:disabled), button[aria-pressed=true] {
  background: var(--bg-hover);
  color: var(--ink-primary);
}
button:focus-visible { outline: 2px solid var(--accent-color); outline-offset: -2px; }
button:active:not(:disabled) { transform: scale(.97); }
button:disabled { opacity: .5; }
.draft-insert, .stash-chat { color: var(--accent-color); }
.draft-save {
  padding-inline: 13px;
  color: white;
  background: var(--accent-color);
  box-shadow: inset 0 1px 1px var(--glass-rim-border-top);
}
.draft-save:hover:not(:disabled) { color: white; background: color-mix(in srgb, var(--accent-color) 88%, black); }
.draft-preview {
  display: grid;
  grid-template-rows: 1fr;
}
.draft-clip { min-height: 0; overflow: hidden; }
header { justify-content: space-between; padding-left: 8px; }
header strong { font-weight: 600; }
.draft-list {
  max-height: clamp(68px, 30dvh, 266px);
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  border-block: 1px solid color-mix(in srgb, var(--ink-secondary) 15%, transparent);
  padding-block: 4px;
  margin: 4px 0 12px;
}
.draft-row {
  width: 100%;
  padding: 10px;
  border-radius: 11px;
  white-space: normal;
  text-align: left;
  font-size: var(--ui-font-menu);
  line-height: 1.55;
  font-weight: 400;
  color: var(--ink-primary);
  gap: 12px;
}
.draft-row > span { min-width: 0; flex: 1; }
.draft-row b { display: block; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.draft-row span span {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  white-space: pre-line;
  overflow-wrap: anywhere;
  overflow: hidden;
}
.draft-row b + span { color: var(--ink-secondary); }
.draft-row svg { flex: none; color: var(--accent-color); }
.draft-list p { padding: 12px; text-align: center; color: var(--ink-secondary); }
@media (max-width: 768px) {
  .draft-input { font-size: max(16px, calc(16px * var(--ui-prose-scale))); line-height: 1.45; }
  .draft-actions { padding-top: 4px; }
  button { min-height: var(--ui-control-h-sm); }
  .draft-list { max-height: clamp(52px, 30dvh, min(230px, 100dvh - 290px)); }
}
@container draft (max-width: 410px) {
  .draft-actions { gap: 4px; }
  .draft-actions button { padding-inline: 8px; gap: 4px; font-size: var(--ui-font-sub); }
  .draft-back span, .draft-save svg { display: none; }
  .draft-back { min-width: var(--ui-control-h-sm); }
}
@container draft (max-width: 320px) {
  .draft-actions button { padding-inline: 5px; }
}
@media (prefers-reduced-motion: no-preference) {
  .draft-fold-enter-active, .draft-fold-leave-active {
    transition: grid-template-rows 290ms var(--ease-tactile), opacity 180ms ease, transform 240ms var(--ease-tactile);
  }
  .draft-fold-leave-active { transition-duration: 190ms, 100ms, 150ms; pointer-events: none; }
  .draft-fold-enter-from, .draft-fold-leave-to {
    grid-template-rows: 0fr;
    transform: translateY(7px);
    opacity: 0;
  }
  .draft-writing { animation: draft-rise 310ms var(--ease-tactile) both; }
  .draft-actions { animation: draft-rise 320ms var(--ease-tactile) 40ms both; }
  @keyframes draft-rise {
    from { opacity: 0; transform: translate(14px, 4px); }
    to { opacity: 1; transform: none; }
  }
}
</style>
