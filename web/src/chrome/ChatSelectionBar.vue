<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { CalendarPlus, BookmarkPlus, Check, Copy, MessageSquarePlus, Sparkles, X } from 'lucide-vue-next'
import { extractCleanSelectionText } from '@/utils/selectionText'
import { POPOVER_CLICK_GUARD_MS } from '@/utils/selectionCapture'
import { useCopyFeedback } from '@/utils/useCopyFeedback'
import { useStageStore } from '@/stores/stageStore'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'
import { registerCommand } from '@/shortcuts/registry'

const studio = useStudioStore()
const scratch = useScratchStore()
const stage = useStageStore()

function planSelection() {
  const text = draft.value?.fullText || draft.value?.quote
  if (!text) return
  stage.openSchedule(
    {
      text,
      source: {
        kind: 'thread',
        ref: studio.activeThreadId,
        workspaceId: studio.isOwnWorkspace(studio.activeWorkspaceId) ? studio.activeWorkspaceId : '',
      },
    },
    studio.isMobile,
  )
  studio.selectionDraft = null
}
const { copied, copy: copyWithFeedback } = useCopyFeedback(500)
let dismissTimer: ReturnType<typeof setTimeout> | null = null

function clearDismissTimer() {
  if (dismissTimer) {
    clearTimeout(dismissTimer)
    dismissTimer = null
  }
}

const TOP_CLEARANCE = 104
const openedAt = ref(0)

const draft = computed(() =>
  studio.selectionDraft?.sourceKind === 'thread' ? studio.selectionDraft : null,
)

const placeBelow = computed(() => {
  const d = draft.value
  if (!d || studio.isMobile) return false
  return d.y < TOP_CLEARANCE && typeof d.bottom === 'number'
})

const posStyle = computed(() => {
  const d = draft.value
  if (!d || studio.isMobile) return {}
  const maxW = typeof window !== 'undefined' ? window.innerWidth : 1200
  const maxH = typeof window !== 'undefined' ? window.innerHeight : 800
  const top = placeBelow.value && typeof d.bottom === 'number'
    ? Math.max(TOP_CLEARANCE, Math.min(maxH - 56, d.bottom))
    : Math.max(60, d.y)
  return {
    left: `${Math.max(224, Math.min(maxW - 224, d.x))}px`,
    top: `${top}px`,
  }
})

async function copySel() {
  const d = draft.value
  if (!d) return
  const text = d.fullText || extractCleanSelectionText(window.getSelection()) || d.quote
  if (!text) return
  if (!(await copyWithFeedback(text))) return
  clearDismissTimer()
  const copiedDraft = d
  dismissTimer = setTimeout(() => {
    dismissTimer = null
    if (studio.selectionDraft === copiedDraft) {
      studio.selectionDraft = null
    }
  }, 500)
}

watch(
  draft,
  (next) => {
    if (next) {
      openedAt.value = Date.now()
      clearDismissTimer()
      copied.value = false
    }
  },
  { immediate: true },
)

function guardClick(action: () => unknown) {
  if (Date.now() - openedAt.value < POPOVER_CLICK_GUARD_MS) return
  void action()
}

onBeforeUnmount(() => {
  clearDismissTimer()
  unregisterShortcuts.forEach(unregister => unregister())
})

const unregisterShortcuts: (() => void)[] = []
onMounted(() => {
  unregisterShortcuts.push(
    registerCommand('selection.explain', explainWhiteboard),
    registerCommand('selection.quote', quoteInChat),
    registerCommand('selection.stash', () => { void saveToScratch() }),
  )
})

function explainWhiteboard() {
  const d = draft.value
  if (!d) return
  studio.openWhiteboardExplain(d.fullText || d.quote, d.surroundingContext)
}

async function saveToScratch() {
  const d = draft.value
  if (!d) return
  const text = d.fullText || d.quote
  studio.selectionDraft = null
  await scratch.addScratch({
    title: studio.activeThread?.title ? tr("摘自 {0}", [studio.activeThread.title]) : tr("对话灵感"),
    content: text,
    sourceKind: 'thread',
    sourceRef: studio.activeThreadId,
  })
}

function quoteInChat() {
  if (studio.isActiveThreadReadOnly) return
  const d = draft.value
  if (!d) return
  studio.insertQuote(d.fullText || d.quote, d.turnId)
  studio.selectionDraft = null
}
</script>

<template>
  <Teleport to="body">
    <div
      v-if="draft"
      class="anchor-pop"
      data-shortcut-selection="true"
      :class="{ mobile: studio.isMobile, below: placeBelow }"
      :style="posStyle"
      @pointerdown.stop
      @mousedown.stop
    >
      <button type="button" class="pop-btn accent" :title="tr('✦ 不明白？进白板边讲边画')" @click="guardClick(explainWhiteboard)">
        <Sparkles :size="13" />
        <span>{{ tr("白板讲解") }}</span>
      </button>
      <button type="button" class="pop-btn" :title="tr('存入随记')" @click="guardClick(saveToScratch)">
        <BookmarkPlus :size="13" />
        <span>{{ tr("存入随记") }}</span>
      </button>
      <button type="button" class="pop-btn" @click="guardClick(planSelection)">
        <CalendarPlus :size="13" /><span>{{ tr('加入日程') }}</span>
      </button>
      <button
        v-if="!studio.isActiveThreadReadOnly"
        type="button"
        class="pop-btn"
        :title="tr('引用到对话框追问')"
        @click="guardClick(quoteInChat)"
      >
        <MessageSquarePlus :size="13" />
        <span>{{ tr("追问") }}</span>
      </button>
      <button type="button" class="pop-btn" :title="tr('复制（保留干净 LaTeX 公式）')" @click="guardClick(copySel)">
        <Check v-if="copied" :size="13" />
        <Copy v-else :size="13" />
        <span>{{ copied ? tr("已复制") : tr("复制") }}</span>
      </button>
      <button type="button" class="pop-close" :title="tr('关闭')" @click="studio.selectionDraft = null">
        <X :size="12" />
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.anchor-pop {
  position: fixed;
  translate: -50% -100%;
  z-index: 80;
  display: flex;
  align-items: center;
  gap: 3px;
  padding: 4px;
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
.anchor-pop.below {
  translate: -50% 0;
}
.pop-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: var(--ui-control-h-sm);
  padding: 0 12px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-control);
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  white-space: nowrap;
}
.pop-btn:hover {
  background: var(--accent-soft);
  color: var(--accent-color);
}
.pop-btn.accent {
  font-weight: 600;
  background: linear-gradient(180deg, color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%, var(--accent-solid) 100%);
  color: #ffffff;
  box-shadow: inset 0 1px 0 var(--accent-solid-highlight);
}
.pop-btn.accent:hover {
  filter: brightness(1.06);
  color: #ffffff;
}
.pop-close {
  width: var(--ui-control-h-sm);
  height: var(--ui-control-h-sm);
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ink-secondary);
}
.anchor-pop.mobile {
  left: 50%;
  top: auto;
  bottom: calc(16px + var(--safe-bottom));
  translate: -50% 0;
  max-width: calc(100vw - 20px);
  flex-wrap: wrap;
  justify-content: center;
}
</style>
