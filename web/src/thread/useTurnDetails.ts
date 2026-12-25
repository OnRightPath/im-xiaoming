import { t as tr } from '@/i18n'
import { markRaw, ref } from 'vue'
import { apiGet } from '@/kernel/protocol'
import type { ToolView, TurnView } from '@/kernel/types'
import { useStudioStore } from '@/stores/studio'

function sharedOwnerOf(threadId?: string): number | undefined {
  if (!threadId) return undefined
  try {
    const studio = useStudioStore()
    const th = studio.threadById.get(threadId)
    return th && !studio.isOwnThread(th) ? th.ownerUserId : undefined
  } catch {
    return undefined
  }
}

export function oneLine(raw?: string): string {
  return (raw || '').replace(/\s+/g, ' ').trim()
}

export function prettyValue(val: unknown): string {
  if (typeof val === 'string') return val
  try {
    return JSON.stringify(val, null, 2)
  } catch {
    return String(val)
  }
}

function markRawSafe<T>(val: T): T {
  if (val !== null && typeof val === 'object') {
    return markRaw(val as object) as T
  }
  return val
}

export function useToolDetailLoader(getIdentity: () => { threadId?: string; turnId?: string }) {
  const expanded = ref<Record<string, boolean>>({})
  const loadingDetail = ref<Record<string, boolean>>({})
  const detailError = ref<Record<string, string>>({})
  const loadedTitle = ref<Record<string, string>>({})

  function needsDetailFetch(tool: ToolView): boolean {
    return Boolean(
      tool.hasDetails &&
        tool.rawInput === undefined &&
        tool.rawOutput === undefined &&
        !loadedTitle.value[tool.toolCallId],
    )
  }

  async function fetchToolDetail(tool: ToolView) {
    const id = tool.toolCallId
    const { threadId, turnId } = getIdentity()
    if (!id || (!turnId && !threadId) || loadingDetail.value[id]) return
    loadingDetail.value[id] = true
    detailError.value[id] = ''
    try {
      const params = new URLSearchParams({ toolCallId: id })
      if (threadId) params.set('threadId', threadId)
      if (turnId) params.set('turnId', turnId)
      const ownerUserId = sharedOwnerOf(threadId)
      if (ownerUserId) params.set('ownerUserId', String(ownerUserId))
      const res = await apiGet<{ tool?: ToolView }>(`/api/query/thread/tool?${params.toString()}`)
      const full = res.tool
      if (full) {
        if (full.title) {
          loadedTitle.value[id] = full.title
          if (full.title.length > tool.title.length) {
            tool.title = full.title
          }
        }
        if (full.rawInput !== undefined) tool.rawInput = markRawSafe(full.rawInput)
        if (full.rawOutput !== undefined) tool.rawOutput = markRawSafe(full.rawOutput)
        tool.hasDetails = false
      }
    } catch (e: unknown) {
      detailError.value[id] = (e instanceof Error && e.message) || tr('加载工具详情失败')
    } finally {
      loadingDetail.value[id] = false
    }
  }

  function toggleTool(tool: ToolView) {
    const id = tool.toolCallId
    const next = !expanded.value[id]
    expanded.value[id] = next
    if (next && needsDetailFetch(tool)) {
      void fetchToolDetail(tool)
    }
  }

  return {
    expanded,
    loadingDetail,
    detailError,
    loadedTitle,
    fetchToolDetail,
    toggleTool,
  }
}

export function useThinkingLoader(getTurn: () => TurnView | undefined) {
  const loadingThinking = ref(false)
  const thinkingError = ref('')

  async function loadFullThinking() {
    const turn = getTurn()
    if (!turn || loadingThinking.value) return
    loadingThinking.value = true
    thinkingError.value = ''
    try {
      const params = new URLSearchParams({ turnId: turn.id })
      if (turn.threadId) params.set('threadId', turn.threadId)
      const ownerUserId = sharedOwnerOf(turn.threadId)
      if (ownerUserId) params.set('ownerUserId', String(ownerUserId))
      const res = await apiGet<{ thinking?: string; thoughtBlocks?: string[] }>(
        `/api/query/thread/thinking?${params.toString()}`,
      )
      turn.thinking = res.thinking || ''
      turn.thinkingOmitted = false
      turn.hasThinking = Boolean(turn.thinking)
      if (turn.blocks?.length) {
        let thoughtIdx = 0
        const list = res.thoughtBlocks || []
        for (const block of turn.blocks) {
          if (block.kind !== 'thought') continue
          if (thoughtIdx < list.length) {
            block.text = list[thoughtIdx]
          } else if (thoughtIdx === 0 && turn.thinking) {
            block.text = turn.thinking
          }
          block.omitted = false
          thoughtIdx++
        }
      }
    } catch (e: unknown) {
      thinkingError.value = (e instanceof Error && e.message) || tr('加载推理过程失败')
    } finally {
      loadingThinking.value = false
    }
  }

  return {
    loadingThinking,
    thinkingError,
    loadFullThinking,
  }
}
