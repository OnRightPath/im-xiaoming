<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { ArrowRight, Pencil, Plus, X } from 'lucide-vue-next'
import ScratchEditor from '@/components/ScratchEditor.vue'
import { t } from '@/i18n'
import type { ScratchView } from '@/kernel/types'
import { useScratchStore } from '@/stores/scratchStore'
import { useUiStore } from '@/stores/uiStore'
import { useStageStore } from '@/stores/stageStore'
import { isImeComposingEvent } from '@/utils/imeGuard'

const emit = defineEmits<{ close: []; insert: [item: ScratchView, append: boolean] }>()
const scratch = useScratchStore()
const stage = useStageStore()
const ui = useUiStore()
const panel = ref<HTMLElement>()
const editing = ref('')
let startY = 0

function outside(e: Event) {
  const target = e.target as Element
  if (!panel.value?.contains(target) && !target.closest('.pick-idea')) emit('close')
}
function escape(e: KeyboardEvent) {
  if (e.key === 'Escape' && !isImeComposingEvent(e)) emit('close')
}
onMounted(() => {
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('keydown', escape)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', outside, true)
  document.removeEventListener('keydown', escape)
})
</script>

<template>
  <section ref="panel" class="draft-preview" :aria-label="t('最近随记')">
    <header @touchstart.passive="startY = $event.touches[0].clientY"
      @touchend.passive="($event.changedTouches[0].clientY - startY > 48) && emit('close')">
      <strong>{{ t('最近随记') }}</strong>
      <button type="button" class="all-drafts" @click="stage.openScratch(ui.isMobile); emit('close')">
        {{ t('全部随记') }}<ArrowRight :size="14" />
      </button>
      <button type="button" :aria-label="t('关闭')" @click="emit('close')"><X :size="16" /></button>
    </header>
    <div class="draft-list">
      <template v-for="item in scratch.openScratches" :key="item.id">
        <ScratchEditor v-if="editing === item.id || scratch.edits[item.id]" :item="item" @done="editing === item.id && (editing = '')" />
        <div v-else class="draft-line">
          <button type="button" class="draft-row" :title="t('插入对话')" @click="emit('insert', item, false)">
            <b v-if="item.title">{{ item.title }}</b>
            <span>{{ item.content }}</span>
          </button>
          <button type="button" class="draft-edit" :title="t('编辑')" :aria-label="t('编辑')" @click="editing = item.id">
            <Pencil :size="15" />
          </button>
          <button type="button" class="draft-append" :title="t('追加到对话末尾')" :aria-label="t('追加到对话末尾')"
            @click="emit('insert', item, true)">
            <Plus :size="17" />
          </button>
        </div>
      </template>
      <p v-if="!scratch.openCount">{{ t('还没有随记') }}</p>
    </div>
  </section>
</template>

<style scoped>
.draft-preview {
  position: absolute; inset: auto 0 calc(100% + 8px); z-index: 8;
  display: flex; flex-direction: column; max-height: min(48dvh, 400px);
  background: var(--glass-bg-dialog); backdrop-filter: var(--glass-composer-blur);
  -webkit-backdrop-filter: var(--glass-composer-blur); box-shadow: var(--glass-composer-shadow);
  border: 1px solid var(--glass-border-strong); border-radius: 20px; padding: 8px;
  color: var(--ink-primary); font-size: var(--ui-font-control);
}
header, .draft-line, button { display: flex; align-items: center; }
header { padding-left: 10px; touch-action: pan-x; }
header strong { margin-right: auto; font-weight: 600; }
button { justify-content: center; min-height: 36px; min-width: 36px; gap: 6px; border-radius: 12px; color: var(--ink-secondary); }
button:hover, button:focus-visible { background: var(--bg-hover); color: var(--accent-color); }
.draft-list { overflow-y: auto; overscroll-behavior: contain; border-top: 1px solid var(--glass-border); }
.draft-row { display: block; flex: 1; min-width: 0; text-align: left; line-height: 1.55; padding: 10px; color: var(--ink-primary); }
.draft-row b, .draft-row span { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; white-space: pre-line; overflow-wrap: anywhere; }
.draft-row b { -webkit-line-clamp: 1; }
.draft-row b + span, p { color: var(--ink-secondary); }
.draft-append { color: var(--accent-color); }
p { text-align: center; padding: 14px; }
@media (max-width: 768px) {
  button { min-width: 44px; min-height: 44px; }
  header::before { content: ''; position: absolute; top: 6px; left: calc(50% - 18px); width: 36px; height: 4px; background: var(--ink-muted); border-radius: 4px; opacity: .5; }
}
@media (prefers-reduced-motion: no-preference) {
  .draft-preview { animation: reveal 160ms var(--ease-out); }
  @keyframes reveal { from { opacity: 0; transform: translateY(8px); } }
}
</style>
