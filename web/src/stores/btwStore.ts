import { t as tr } from '@/i18n'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { Agent } from '@/kernel/types'
import { useAuthStore } from './auth'
import { useStudioStore } from './studio'

export interface BtwMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  agentName?: string
  model?: string
  durationMs?: number
  error?: boolean
}

interface BtwSseFrame {
  event: string
  data: string
}

function parseSseBuffer(buffer: string): { frames: BtwSseFrame[]; remainder: string } {
  const normalized = buffer.replace(/\r\n/g, '\n')
  const parts = normalized.split('\n\n')
  const remainder = parts.pop() ?? ''
  const frames: BtwSseFrame[] = []
  for (const raw of parts) {
    if (!raw.trim()) continue
    let event = 'message'
    const dataLines: string[] = []
    for (const line of raw.split('\n')) {
      if (line.startsWith(':')) continue
      if (line.startsWith('event:')) {
        event = line.slice(6).trim()
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart())
      }
    }
    if (dataLines.length > 0) {
      frames.push({ event, data: dataLines.join('\n') })
    }
  }
  return { frames, remainder }
}

/**
 * Ephemeral in-memory Pinia store for `/btw` private side-questions.
 * Never persists to journal, localStorage, or shared state.
 */
export const useBtwStore = defineStore('btw', () => {
  const isOpen = ref(false)
  const minimized = ref(false)
  const selectedAgentId = ref('')
  const selectedModel = ref('')
  const draft = ref('')
  const messages = ref<BtwMessage[]>([])
  const streaming = ref(false)
  const error = ref('')
  const activeContextKey = ref('')

  let abortCtrl: AbortController | null = null
  let reqSeq = 0
  let msgSeq = 0

  const callableAgents = computed<Agent[]>(() => {
    const studio = useStudioStore()
    const auth = useAuthStore()
    const isAdmin = auth.user?.role === 'admin'
    const allowed = auth.user?.allowedAgents
    const allowAll = !Array.isArray(allowed) || allowed.length === 0 || allowed.includes('*')
    return studio.agents.filter((a) => {
      if (a.enabled === false) return false
      if (a.backend === 'isolated' || a.id.startsWith('isolated-') || Boolean(a.sandboxId)) return false
      if (a.adminOnly && !isAdmin) return false
      if (!isAdmin && !allowAll && !allowed.includes(a.id)) return false
      return true
    })
  })

  const effectiveAgent = computed<Agent | null>(() => {
    const list = callableAgents.value
    if (!list.length) return null
    if (selectedAgentId.value) {
      const picked = list.find((a) => a.id === selectedAgentId.value)
      if (picked) return picked
    }
    const studio = useStudioStore()
    const curId = studio.activeThread?.agentId || studio.draftAgentId
    if (curId) {
      const match = list.find((a) => a.id === curId)
      if (match) return match
    }
    return list[0]
  })

  function currentContextKey(): string {
    const studio = useStudioStore()
    return `${studio.activeOwnerUserId || 0}:${studio.activeThreadId || ''}:${studio.activeWorkspace?.id || ''}`
  }

  function syncContextIfChanged() {
    const key = currentContextKey()
    if (activeContextKey.value && activeContextKey.value !== key) {
      cancel()
      messages.value = []
      error.value = ''
    }
    activeContextKey.value = key
  }

  function open(initialQuestion?: string) {
    syncContextIfChanged()
    if (!selectedAgentId.value && effectiveAgent.value) {
      selectedAgentId.value = effectiveAgent.value.id
    }
    isOpen.value = true
    minimized.value = false
    error.value = ''
    const q = (initialQuestion || '').trim()
    if (q) {
      draft.value = ''
      void ask(q)
    }
  }

  function cancel() {
    abortCtrl?.abort()
    abortCtrl = null
    reqSeq++
    streaming.value = false
  }

  function clear() {
    cancel()
    messages.value = []
    error.value = ''
  }

  function close() {
    cancel()
    isOpen.value = false
    minimized.value = false
    error.value = ''
  }

  function reset() {
    close()
    messages.value = []
    draft.value = ''
    selectedAgentId.value = ''
    selectedModel.value = ''
    activeContextKey.value = ''
  }

  async function ask(rawQuestion?: string) {
    const question = (rawQuestion ?? draft.value).trim()
    if (!question || streaming.value) return
    syncContextIfChanged()
    const studio = useStudioStore()
    const epoch = studio.sessionEpoch
    const seq = ++reqSeq

    error.value = ''
    if (rawQuestion === undefined) draft.value = ''

    const history = messages.value
      .filter((m) => !m.error && m.content.trim())
      .slice(-10)
      .map((m) => ({ role: m.role, content: m.content }))

    const userMsg: BtwMessage = { id: `btw-u-${++msgSeq}`, role: 'user', content: question }
    const assistantMsg: BtwMessage = {
      id: `btw-a-${++msgSeq}`,
      role: 'assistant',
      content: '',
      agentName: effectiveAgent.value?.name,
      model: selectedModel.value || effectiveAgent.value?.defaultModel,
    }
    messages.value = [...messages.value, userMsg, assistantMsg]
    streaming.value = true

    const ctrl = new AbortController()
    abortCtrl = ctrl
    const agent = effectiveAgent.value

    try {
      const res = await fetch('/api/btw/ask', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
        signal: ctrl.signal,
        body: JSON.stringify({
          ownerUserId: studio.activeOwnerUserId || 0,
          threadId: studio.activeThreadId || '',
          workspaceId: studio.activeWorkspace?.id || '',
          question,
          history,
          agentId: agent?.id || '',
          model: selectedModel.value || '',
        }),
      })

      if (seq !== reqSeq || epoch !== studio.sessionEpoch) return

      if (!res.ok) {
        const body = await res.json().catch(() => ({}))
        const msg =
          body && typeof body === 'object' && typeof (body as { error?: unknown }).error === 'string'
            ? (body as { error: string }).error
            : `HTTP ${res.status}`
        throw new Error(msg)
      }

      if (!res.body) {
        throw new Error(tr('响应流不可用'))
      }

      const reader = res.body.getReader()
      const decoder = new TextDecoder()
      let buffer = ''

      const updateAssistant = (patch: Partial<BtwMessage> | ((cur: BtwMessage) => BtwMessage)) => {
        const list = messages.value
        const idx = list.findIndex((m) => m.id === assistantMsg.id)
        if (idx < 0) return
        const next = list.slice()
        next[idx] = typeof patch === 'function' ? patch(next[idx]) : { ...next[idx], ...patch }
        messages.value = next
      }

      const handleFrame = (frame: BtwSseFrame) => {
        let parsed: Record<string, unknown> = {}
        try {
          parsed = JSON.parse(frame.data) as Record<string, unknown>
        } catch {
          return
        }
        if (frame.event === 'meta') {
          updateAssistant({
            agentName: typeof parsed.agentName === 'string' && parsed.agentName ? parsed.agentName : assistantMsg.agentName,
            model: typeof parsed.model === 'string' && parsed.model ? parsed.model : assistantMsg.model,
          })
        } else if (frame.event === 'delta') {
          const delta = typeof parsed.text === 'string' ? parsed.text : ''
          if (delta) {
            updateAssistant((cur) => ({ ...cur, content: cur.content + delta }))
          }
        } else if (frame.event === 'done') {
          const finalText = typeof parsed.text === 'string' ? parsed.text : ''
          const durationMs = typeof parsed.durationMs === 'number' ? parsed.durationMs : undefined
          updateAssistant((cur) => ({
            ...cur,
            content: cur.content || finalText,
            durationMs,
          }))
        } else if (frame.event === 'error') {
          const errText = typeof parsed.error === 'string' ? parsed.error : tr('旁路提问失败')
          error.value = errText
          updateAssistant((cur) => ({
            ...cur,
            error: true,
            content: cur.content || errText,
          }))
        }
      }

      for (;;) {
        const { done, value } = await reader.read()
        if (seq !== reqSeq || epoch !== studio.sessionEpoch) {
          void reader.cancel().catch(() => {})
          return
        }
        if (value) {
          buffer += decoder.decode(value, { stream: !done })
          const { frames, remainder } = parseSseBuffer(buffer)
          buffer = remainder
          for (const f of frames) handleFrame(f)
        }
        if (done) {
          if (buffer.trim()) {
            const { frames } = parseSseBuffer(buffer + '\n\n')
            for (const f of frames) handleFrame(f)
          }
          break
        }
      }
    } catch (e: unknown) {
      if ((e as { name?: string })?.name === 'AbortError' || seq !== reqSeq || epoch !== studio.sessionEpoch) {
        return
      }
      const msg = e instanceof Error && e.message ? e.message : tr('旁路提问失败，请重试')
      error.value = msg
      const list = messages.value
      const idx = list.findIndex((m) => m.id === assistantMsg.id)
      if (idx >= 0) {
        const next = list.slice()
        next[idx] = { ...next[idx], error: true, content: next[idx].content || msg }
        messages.value = next
      }
    } finally {
      if (abortCtrl === ctrl) abortCtrl = null
      if (seq === reqSeq) streaming.value = false
    }
  }

  return {
    isOpen,
    minimized,
    selectedAgentId,
    selectedModel,
    draft,
    messages,
    streaming,
    error,
    callableAgents,
    effectiveAgent,
    open,
    ask,
    cancel,
    clear,
    close,
    reset,
  }
})
