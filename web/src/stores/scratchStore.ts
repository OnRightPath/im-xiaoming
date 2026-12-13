import { computed, onScopeDispose, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { dispatchCommand } from '@/kernel/protocol'
import type { ScratchView } from '@/kernel/types'
import { useAuthStore } from './auth'
import { useStudioStore } from './studio'
import { useStageStore } from './stageStore'

export function scratchText(item: ScratchView) {
  return [item.title, item.content].filter(Boolean).join('\n\n')
}

/**
 * Non-linear Scratchpad (Idea Inbox) store.
 * Decouples durable event-sourced scratch items from whichever trigger/UI surfaces feed them.
 */
export const useScratchStore = defineStore('scratch', () => {
  const auth = useAuthStore()
  const studio = useStudioStore()
  const stage = useStageStore()
  const toast = ref('')
  const composerDraft = ref('')
  const composerSourceId = ref('')
  const dialogueInsert = ref('')

  watch(composerDraft, value => {
    if (!value) composerSourceId.value = ''
  }, { flush: 'sync' })

  let toastTimer: ReturnType<typeof setTimeout> | null = null

  function clearSession() {
    clearComposerDraft()
    composerSourceId.value = ''
    dialogueInsert.value = ''
    toast.value = ''
    if (toastTimer !== null) clearTimeout(toastTimer)
    toastTimer = null
  }

  watch([() => studio.sessionEpoch, () => auth.user?.id, () => auth.user?.username], clearSession, { flush: 'sync' })
  onScopeDispose(clearSession)

  function clearComposerDraft() {
    composerDraft.value = ''
  }

  const allScratches = computed<ScratchView[]>(() => studio.projected.scratches || [])
  const groupedScratches = computed(() => {
    const open: ScratchView[] = []
    const promoted: ScratchView[] = []
    const archived: ScratchView[] = []
    for (const s of allScratches.value) {
      if (s.status === 'open') open.push(s)
      else if (s.status === 'promoted') promoted.push(s)
      else if (s.status === 'archived') archived.push(s)
    }
    return { open, promoted, archived }
  })
  const openScratches = computed(() => groupedScratches.value.open)
  const promotedScratches = computed(() => groupedScratches.value.promoted)
  const archivedScratches = computed(() => groupedScratches.value.archived)
  const openCount = computed(() => openScratches.value.length)

  function flash(msg: string) {
    toast.value = msg
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = setTimeout(() => {
      toastTimer = null
      if (toast.value === msg) toast.value = ''
    }, 2400)
  }

  async function addScratch(input: {
    content: string
    title?: string
    workspaceId?: string
    sourceKind?: 'thread' | 'file' | 'whiteboard' | 'manual'
    sourceRef?: string
    tags?: string[]
  }) {
    const content = input.content.trim()
    const title = (input.title || '').trim()
    if (!content && !title) return null
    const epoch = studio.sessionEpoch
    const res = await dispatchCommand<{ scratch: ScratchView }>('scratch.create', {
      workspaceId: input.workspaceId ?? studio.activeWorkspace?.id ?? '',
      title,
      content,
      sourceKind: input.sourceKind || 'manual',
      sourceRef: input.sourceRef || '',
      tags: input.tags || [],
    })
    if (epoch !== studio.sessionEpoch) return null
    flash('已存入草稿区')
    return res.scratch
  }

  async function updateScratch(
    id: string,
    patch: { title?: string; content?: string; status?: string; tags?: string[]; workspaceId?: string },
  ) {
    await dispatchCommand('scratch.update', { id, ...patch })
  }

  async function deleteScratch(id: string) {
    await dispatchCommand('scratch.delete', { id })
  }

  async function promoteToDialogue(sc: ScratchView, sendImmediately = false) {
    const epoch = studio.sessionEpoch
    const threadId = studio.activeThreadId
    const text = scratchText(sc)
    await updateScratch(sc.id, { status: 'promoted' })
    if (epoch !== studio.sessionEpoch || threadId !== studio.activeThreadId) return
    stage.closeSpoke()
    if (sendImmediately) {
      await studio.sendMessage(text, false)
    } else {
      // Bring the complete draft across, without the quote length limit.
      dialogueInsert.value = text
    }
  }

  return {
    toast,
    composerDraft,
    composerSourceId,
    dialogueInsert,
    allScratches,
    openScratches,
    promotedScratches,
    archivedScratches,
    openCount,
    clearComposerDraft,
    addScratch,
    updateScratch,
    deleteScratch,
    promoteToDialogue,
  }
})
