import type { ComputedRef, Ref } from 'vue'
import type { Agent, ThreadView, WorkspaceView } from '@/kernel/types'
import { buildInitialWhiteboardPrompt } from '@/kernel/whiteboardSpec'
import { storeWhiteboardSeed, type AgentPref } from '@/utils/userPrefs'
import type { TaskAnchor } from '@/stores/whiteboardOrigin'
import { useStageStore } from './stageStore'
import { useUiStore } from './uiStore'

interface WhiteboardDeps {
  activeThread: ComputedRef<ThreadView | null>
  activeWorkspace: ComputedRef<WorkspaceView | null>
  isCanvasReadOnly: ComputedRef<boolean>
  fallbackOwnWorkspaceId: ComputedRef<string>
  agents: Ref<Agent[]>
  getAgentPref: (agentId: string) => AgentPref
  sendMessage: (content: string) => Promise<void>
}

export function createWhiteboardActions({
  activeThread,
  activeWorkspace,
  isCanvasReadOnly,
  fallbackOwnWorkspaceId,
  agents,
  getAgentPref,
  sendMessage,
}: WhiteboardDeps) {
  const ui = useUiStore()
  const stage = useStageStore()

  function resolveOwnWorkspaceId() {
    const ws = activeWorkspace.value
    if (ws && !ws.ownerUserId && !isCanvasReadOnly.value) return ws.id
    return fallbackOwnWorkspaceId.value || 'ws-default'
  }

  function makeSeed(quote: string, surroundingContext?: string) {
    return {
      quote: quote.trim().slice(0, 2400),
      surroundingContext: surroundingContext?.slice(0, 1800) || undefined,
      sourceTitle: activeThread.value?.title || activeWorkspace.value?.name || '',
    }
  }

  function openWhiteboardExplain(quote: string, surroundingContext?: string, file?: TaskAnchor) {
    const turnId = ui.selectionDraft?.turnId
    const readOnlyShared = isCanvasReadOnly.value || Boolean(activeWorkspace.value?.ownerUserId)
    const workspaceId = resolveOwnWorkspaceId()
    const threadId = activeThread.value?.id
    const origin = readOnlyShared
      ? undefined
      : file
        ? { ...file, threadId }
        : turnId && threadId
          ? { turnId, threadId }
          : undefined
    ui.selectionDraft = null
    const seed = makeSeed(quote, surroundingContext)
    if (!seed.quote) return
    stage.openWhiteboard({ ...seed, workspaceId, origin, personal: readOnlyShared })
    if (ui.isMobile) {
      ui.railOpen = false
    }
  }

  function openWhiteboardInNewTab(
    quote: string,
    surroundingContext?: string,
    existingThreadId?: string,
  ) {
    ui.selectionDraft = null
    const seed = makeSeed(quote, surroundingContext)
    if (!seed.quote && !existingThreadId) return
    const wsId = resolveOwnWorkspaceId()
    const agentId = activeThread.value?.agentId || ''
    const ag = agents.value.find((a) => a.id === agentId)
    const agPref = agentId ? getAgentPref(agentId) : {}
    const urlParams = new URLSearchParams({ view: 'whiteboard' })
    if (seed.quote) {
      const sid = storeWhiteboardSeed({
        ...seed,
        workspaceId: wsId,
        agentId,
        model: activeThread.value?.model || ag?.defaultModel || agPref.model || '',
        mode: activeThread.value?.mode || agPref.mode || '',
        createdAt: Date.now(),
      })
      if (!sid && !existingThreadId) {
        stage.openWhiteboard(seed)
        return
      }
      if (sid) urlParams.set('sid', sid)
    }
    if (existingThreadId) {
      urlParams.set('threadId', existingThreadId)
    }
    const url = `${window.location.origin}/?${urlParams.toString()}`
    const win = window.open(url, '_blank')
    if (!win && !existingThreadId && seed.quote) {
      void askWhiteboardExplain(seed.quote, surroundingContext)
    }
  }

  async function askWhiteboardExplain(quote: string, surroundingContext?: string) {
    ui.selectionDraft = null
    await sendMessage(buildInitialWhiteboardPrompt(makeSeed(quote, surroundingContext)))
  }

  return { openWhiteboardExplain, openWhiteboardInNewTab, askWhiteboardExplain }
}
