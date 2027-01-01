import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import type { AgendaSource } from '@/kernel/journal.generated'
import type { TaskAnchor } from '@/stores/whiteboardOrigin'
import type { CanvasLens } from '@/kernel/types'

export type ActiveSpoke = 'none' | 'canvas' | 'whiteboard' | 'scratch' | 'schedule'

export interface ScheduleSeed {
  text?: string
  source?: AgendaSource
  itemId?: string
  pending?: boolean
  due?: string
  parentId?: string
}

export interface InShellWhiteboardSeed {
  origin?: TaskAnchor
  workspaceId?: string
  threadId?: string
  personal?: boolean
  launch?: Promise<void>
  promptId?: string
  quote: string
  surroundingContext?: string
  sourceTitle?: string
  nonce: number
}

export const COMPACT_SPOKE_BREAKPOINT = 960

function isCompactViewport(): boolean {
  return typeof window !== 'undefined' && window.innerWidth <= COMPACT_SPOKE_BREAKPOINT
}

/**
 * Hub-and-Spokes Stage Store (V4 Architecture).
 *
 * Dialogue is always the Protagonist Hub. Opening a file/web artifact naturally opens
 * the Canvas spoke (instant editing); selecting confusing text opens Whiteboard;
 * capturing non-linear ideas routes to Scratchpad.
 *
 * Implements 1.B Auto-Slide Approval: whenever a blocking PermissionCard or AskQuestionCard
 * arrives while a spoke is focused, the Dialogue companion automatically slides open and
 * retracts once resolved (unless manually pinned open by the user).
 */
export const useStageStore = defineStore('stage', () => {
  const activeSpoke = ref<ActiveSpoke>('none')
  const canvasLens = ref<CanvasLens>('files')
  const dialogueExpanded = ref(false)
  const dialoguePinned = ref(false)
  const autoSlideApproval = ref(false)
  const scratchFocusId = ref('')
  const scheduleSeed = ref<ScheduleSeed | null>(null)
  const whiteboardSeed = ref<InShellWhiteboardSeed | null>(null)
  const pendingApprovalCount = ref(0)

  const spokeOpen = computed(() => activeSpoke.value !== 'none')

  /**
   * True when Dialogue is currently shown as a side companion next to an active spoke.
   * Either user pinned/expanded it, or 1.B auto-slid it open for a blocking approval.
   */
  const companionOpen = computed(
    () => spokeOpen.value && (dialogueExpanded.value || dialoguePinned.value || autoSlideApproval.value),
  )

  function collapseCompanionIfCompact(fullScreen = false) {
    // At <= 960px, .dialogue-pane.companion becomes a full-screen fixed overlay (z-index: 47)
    // that would completely cover any opened spoke unless cleared.
    if (fullScreen || isCompactViewport()) {
      dialoguePinned.value = false
      autoSlideApproval.value = false
    }
  }

  const previewOrigin = ref<{ spoke: ActiveSpoke; lens: CanvasLens } | null>(null)
  const dialoguePreview = computed(() => activeSpoke.value === 'canvas' && canvasLens.value === 'files'
    && previewOrigin.value?.spoke === 'none')

  function closePreview() {
    const origin = previewOrigin.value
    closeSpoke()
    if (origin && origin.spoke !== 'none') {
      canvasLens.value = origin.lens
      activeSpoke.value = origin.spoke
    }
  }

  function openCanvas(lens: CanvasLens = 'files', preview = false) {
    if (!preview) previewOrigin.value = null
    else if (activeSpoke.value !== 'canvas' || canvasLens.value !== 'files') {
      previewOrigin.value = { spoke: activeSpoke.value, lens: canvasLens.value }
    }
    collapseCompanionIfCompact()
    canvasLens.value = lens
    activeSpoke.value = 'canvas'
    if (!dialoguePinned.value) {
      dialogueExpanded.value = dialoguePreview.value && !isCompactViewport()
    }
  }

  function openWhiteboard(seed?: Omit<InShellWhiteboardSeed, 'nonce'>) {
    collapseCompanionIfCompact()
    if (seed) {
      whiteboardSeed.value = { ...seed, nonce: Date.now() + Math.random() }
    }
    activeSpoke.value = 'whiteboard'
    if (!dialoguePinned.value) {
      dialogueExpanded.value = false
    }
  }

  function openScratch(fullScreen = false, focusId = '') {
    scratchFocusId.value = focusId
    collapseCompanionIfCompact(fullScreen)
    activeSpoke.value = 'scratch'
    if (!dialoguePinned.value) {
      dialogueExpanded.value = false
    }
  }

  function toggleScratch() {
    if (activeSpoke.value === 'scratch') {
      closeSpoke()
    } else {
      openScratch()
    }
  }

  function closeScratch() {
    if (activeSpoke.value === 'scratch') {
      closeSpoke()
    }
  }

  function closeWhiteboard() {
    if (activeSpoke.value === 'whiteboard') {
      closeSpoke()
    }
  }

  function openSchedule(seed?: ScheduleSeed, fullScreen = false) {
    scheduleSeed.value = seed || null
    collapseCompanionIfCompact(fullScreen)
    activeSpoke.value = 'schedule'
    if (!dialoguePinned.value) {
      dialogueExpanded.value = false
    }
  }

  function toggleSchedule() {
    if (activeSpoke.value === 'schedule') {
      closeSpoke()
    } else {
      openSchedule()
    }
  }

  function closeSchedule() {
    if (activeSpoke.value === 'schedule') {
      closeSpoke()
    }
  }

  function closeSpoke() {
    previewOrigin.value = null
    activeSpoke.value = 'none'
    autoSlideApproval.value = false
    dialogueExpanded.value = false
  }

  function toggleCompanion() {
    if (!spokeOpen.value) return
    if (companionOpen.value) {
      dialogueExpanded.value = false
      dialoguePinned.value = false
      autoSlideApproval.value = false
    } else {
      dialogueExpanded.value = true
      dialoguePinned.value = true
    }
  }

  /**
   * Called reactively whenever blocking approvals (pending PermissionCard or unanswered AskQuestionCard)
   * change in the active thread. Implements 1.B auto-slide & auto-retract.
   */
  function syncBlockingApprovals(count: number) {
    const prev = pendingApprovalCount.value
    pendingApprovalCount.value = count
    if (!spokeOpen.value) {
      autoSlideApproval.value = false
      return
    }
    if (count > 0 && prev === 0) {
      autoSlideApproval.value = true
    } else if (count === 0) {
      autoSlideApproval.value = false
    }
  }

  function reset() {
    previewOrigin.value = null
    activeSpoke.value = 'none'
    canvasLens.value = 'files'
    dialogueExpanded.value = false
    dialoguePinned.value = false
    autoSlideApproval.value = false
    scratchFocusId.value = ''
    scheduleSeed.value = null
    whiteboardSeed.value = null
    pendingApprovalCount.value = 0
  }

  return {
    activeSpoke,
    canvasLens,
    spokeOpen,
    dialogueExpanded,
    dialoguePinned,
    autoSlideApproval,
    companionOpen,
    scratchFocusId,
    scheduleSeed,
    whiteboardSeed,
    pendingApprovalCount,
    openCanvas,
    closePreview,
    dialoguePreview,
    previewingWhiteboard: computed(() => activeSpoke.value === 'canvas' && previewOrigin.value?.spoke === 'whiteboard'),
    openWhiteboard,
    openScratch,
    toggleScratch,
    closeScratch,
    closeWhiteboard,
    openSchedule,
    toggleSchedule,
    closeSchedule,
    closeSpoke,
    toggleCompanion,
    syncBlockingApprovals,
    reset,
  }
})
