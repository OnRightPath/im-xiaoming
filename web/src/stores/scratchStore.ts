import { t } from '@/i18n'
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
  const dialogueInsert = ref<ScratchView | null>(null)
  const canUndo = ref(false)
  let undoAction: (() => Promise<void>) | undefined
  const sending = ref(false)
  const edits = ref<Record<string, { title: string; content: string; base: ScratchView }>>({})
  let toastTimer: ReturnType<typeof setTimeout> | null = null

  function clearSession() {
    clearComposerDraft()
    dialogueInsert.value = null
    edits.value = {}
    sending.value = false
    undoAction = undefined
    canUndo.value = false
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
  const openScratches = computed(() => allScratches.value.filter(sc => sc.status === 'open'))
  const openCount = computed(() => openScratches.value.length)

  function flash(msg: string, undo?: () => Promise<void>) {
    undoAction = undo
    canUndo.value = !!undo
    toast.value = msg
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = setTimeout(() => {
      toastTimer = null
      toast.value = ''
      undoAction = undefined
      canUndo.value = false
    }, undo ? 6000 : 2400)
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
    flash(t('已存入随记'))
    return res.scratch
  }

  async function updateScratch(
    id: string,
    patch: { title?: string; content?: string; status?: string; tags?: string[]; workspaceId?: string },
    version = allScratches.value.find(sc => sc.id === id)?.version,
  ) {
    await dispatchCommand('scratch.update', { id, version, ...patch })
  }

  async function undo() {
    const action = undoAction
    if (!action) return
    const epoch = studio.sessionEpoch
    flash(t('正在撤销…'))
    const pending = toastTimer
    try {
      await action()
      if (epoch === studio.sessionEpoch && toastTimer === pending) flash(t('已撤销操作'))
    } catch {
      if (epoch === studio.sessionEpoch) studio.setError(t('撤销失败'))
    }
  }

  async function deleteScratch(sc: ScratchView) {
    const epoch = studio.sessionEpoch
    const copy = { ...sc }
    try {
      await dispatchCommand('scratch.delete', { id: sc.id, version: sc.version })
      if (epoch !== studio.sessionEpoch) return
      flash(t('已删除随记'), async () => {
        await dispatchCommand('scratch.create', copy)
      })
    } catch {
      if (epoch === studio.sessionEpoch) studio.setError(t('删除失败'))
    }
  }

  async function markUsed(items: ScratchView[]) {
    const epoch = studio.sessionEpoch
    // A failed status write must never cause the composer to retry an accepted message.
    try {
      await Promise.all(items.filter(sc => openScratches.value.some(current =>
        current.id === sc.id && scratchText(current) === scratchText(sc)
      )).map(sc => updateScratch(sc.id, { status: 'promoted' })))
    } catch {
      if (epoch === studio.sessionEpoch) studio.setError(t('消息已发送，随记状态更新失败'))
    }
  }

  async function promoteToDialogue(sc: ScratchView, sendImmediately = false) {
    if (!sendImmediately) {
      stage.closeSpoke()
      dialogueInsert.value = { ...sc }
      return
    }
    if (sending.value) return
    const epoch = studio.sessionEpoch
    const thread = studio.activeThreadId
    sending.value = true
    const copy = { ...sc }
    try {
      await studio.sendMessage(scratchText(copy), false)
      if (epoch !== studio.sessionEpoch) return
      if (stage.activeSpoke === 'scratch' && (!thread || studio.activeThreadId === thread)) stage.closeSpoke()
      await markUsed([copy])
    } catch {
      if (epoch === studio.sessionEpoch) studio.setError(t('发送失败'))
    } finally {
      if (epoch === studio.sessionEpoch) sending.value = false
    }
  }

  return {
    toast,
    composerDraft,
    flash,
    canUndo,
    undo,
    edits,
    sending,
    markUsed,
    dialogueInsert,
    allScratches,
    openScratches,
    openCount,
    clearComposerDraft,
    addScratch,
    updateScratch,
    deleteScratch,
    promoteToDialogue,
  }
})
