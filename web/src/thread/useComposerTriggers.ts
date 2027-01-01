import { t as tr } from '@/i18n'
import { computed, nextTick, ref, watch, type ComputedRef, type Ref } from 'vue'
import type { Agent, SlashCommand, ThreadView } from '@/kernel/types'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'

export function isSlashCommand(text: string): boolean {
  return /^\/[\p{L}\p{N}_-][\p{L}\p{N}_:-]*(?:\s|$)/u.test(text)
}

function isInsideCodeBeforeCursor(before: string): boolean {
  if ((before.match(/```/g)?.length || 0) % 2 === 1) return true
  const outsideFences = before.replace(/```[\s\S]*?```/g, ' ')
  const currentLine = outsideFences.slice(outsideFences.lastIndexOf('\n') + 1)
  return (currentLine.match(/`/g)?.length || 0) % 2 === 1
}

function isCompositionEchoInput(e: Event, compositionEnded: boolean): boolean {
  if (typeof InputEvent === 'undefined' || !(e instanceof InputEvent)) {
    // Before our compositionend runs, Vue v-model dispatches a plain Event('input')
    // inside its built-in compositionend handler.
    return !compositionEnded
  }
  if (e.isComposing) return true
  return (e.inputType || '').toLowerCase().includes('composition')
}

// Aligned with backend isDisallowedBeforeMention: ASCII '@' or full-width '＠'
// triggers whenever not preceded by an email/identifier char or another '@'.
const ACTIVE_MENTION_RE = /(?:^|[^A-Za-z0-9._%+\-@＠])[@＠]([^\s@＠`"'.,;:!?，。：；！？、/()（）[\]【】]*)$/

/**
 * Encapsulates IME composition locking/echo-suppression, slash-command lookup,
 * and `@mention` cursor tracking & insertion for `ComposerBar`.
 */
export function useComposerTriggers(options: {
  draft: Ref<string>
  textareaEl: Ref<HTMLTextAreaElement | null>
  drawerOpen: Ref<boolean>
  activeThread: ComputedRef<ThreadView | null | undefined>
  currentAgent: ComputedRef<Agent | null | undefined>
  hasAttachments: ComputedRef<boolean>
  scheduleResize: (val: string) => void
  closeOpenMenu: () => void
}) {
  const studio = useStudioStore()
  const auth = useAuthStore()
  const { draft, textareaEl, drawerOpen, activeThread, currentAgent, hasAttachments } = options

  const slashAgentId = computed(() => {
    const thread = activeThread.value
    if (thread?.kind === 'group' && thread.groupMembers?.length) return thread.groupHostId || thread.groupMembers[0]
    return currentAgent.value?.id || ''
  })
  const builtinSlashCommands = computed<SlashCommand[]>(() => [
    {
      name: 'btw',
      description: tr('私密提问，仅自己可见'),
      inputHint: tr('问题'),
    },
  ])
  const slashCommands = computed<SlashCommand[]>(() => studio.agentMetaFor(slashAgentId.value)?.commands || [])
  const slashDismissed = ref(false)
  const slashActiveIdx = ref(0)

  const slashOpen = computed(() => !drawerOpen.value && !slashDismissed.value && /^\/[^\s/]*$/u.test(draft.value))
  const slashQuery = computed(() => (slashOpen.value ? draft.value.slice(1).toLowerCase() : ''))
  const btwCommand = computed<string | undefined>(() => {
    const match = /^\/btw(?:\s+([\s\S]*))?$/i.exec(draft.value.trimStart())
    if (!match) return undefined
    return (match[1] || '').trim()
  })
  const agendaCommand = computed(() => {
    if (hasAttachments.value) return
    const match = /^\/(日程|agenda)\s+([\s\S]*)$/i.exec(draft.value)
    if (match && !slashCommands.value.some((command) => command.name.toLowerCase() === match[1].toLowerCase())) {
      return match[2].trim()
    }
  })
  const slashInputHint = computed(() => {
    if (btwCommand.value !== undefined) return tr('回车私密提问')
    if (agendaCommand.value !== undefined) return tr('回车预览个人日程')
    if (slashOpen.value && draft.value === '/' && !slashCommands.value.length) {
      return studio.probingAgent ? tr('正在获取命令…') : tr('未获取到命令列表，仍可直接输入 /命令')
    }
    const name = /^\/(\S+)[ \t]+$/.exec(draft.value)?.[1]
    return name && slashCommands.value.find((command) => command.name === name)?.inputHint
  })

  watch([slashOpen, slashAgentId, () => studio.activeThreadId], ([open, id, threadId]) => {
    if (open && id) void studio.loadAgentMeta(id, false, Boolean(threadId))
  })

  const filteredSlashCommands = computed(() => {
    const q = slashQuery.value
    const list = slashCommands.value
    if (!q) {
      const existing = new Set(list.map((c) => c.name.toLowerCase()))
      const extras = builtinSlashCommands.value.filter((c) => !existing.has(c.name.toLowerCase()))
      return [...list, ...extras]
    }
    const builtins = builtinSlashCommands.value.filter(
      (c) => c.name.toLowerCase().includes(q) || (c.description || '').toLowerCase().includes(q),
    )
    const builtinNames = new Set(builtins.map((c) => c.name.toLowerCase()))
    const matches = [
      ...builtins,
      ...list.filter(
        (c) =>
          !builtinNames.has(c.name.toLowerCase()) &&
          (c.name.toLowerCase().includes(q) || (c.description || '').toLowerCase().includes(q)),
      ),
    ]
    const rank = (name: string) => (name === q ? 0 : name.startsWith(q) ? 1 : 2)
    return matches.sort((left, right) => rank(left.name.toLowerCase()) - rank(right.name.toLowerCase()))
  })

  const showSlash = computed(() => slashOpen.value && filteredSlashCommands.value.length > 0)

  const liveInputText = ref('')
  const mentionCursor = ref(0)
  const mentionDismissed = ref(false)
  const mentionActiveIdx = ref(0)
  let isImeComposing = false
  let pendingImeLock: { text: string; caret: number; expiresAt: number; compositionEnded: boolean } | null = null

  function clearImeLock() {
    pendingImeLock = null
  }

  function resetImeState() {
    pendingImeLock = null
    isImeComposing = false
  }

  function getIsImeComposing() {
    return isImeComposing
  }

  function applyTextareaSnapshot(el: HTMLTextAreaElement | null, text: string, caret: number) {
    if (el && el.value !== text) {
      el.value = text
      el.setSelectionRange(caret, caret)
    }
    draft.value = text
    liveInputText.value = text
    mentionCursor.value = caret
  }

  function armImeLock(el: HTMLTextAreaElement | null, text: string, caret: number, ttlMs: number) {
    pendingImeLock = { text, caret, expiresAt: Date.now() + ttlMs, compositionEnded: false }
    isImeComposing = false
    // Blur forces active mobile/Chinese IME composition to flush/abort so delayed
    // compositionend or echo inputs cannot overwrite the locked value.
    el?.blur()
  }

  function syncMentionCursor() {
    const el = textareaEl.value
    if (el) {
      if (el.value !== liveInputText.value) liveInputText.value = el.value
      const nextCursor = typeof el.selectionStart === 'number' ? el.selectionStart : el.value.length
      if (nextCursor !== mentionCursor.value) mentionCursor.value = nextCursor
    } else if (mentionCursor.value !== liveInputText.value.length) {
      mentionCursor.value = liveInputText.value.length
    }
  }

  function onCompositionStart() {
    isImeComposing = true
    pendingImeLock = null
  }

  function onCompositionEnd(e: Event) {
    isImeComposing = false
    const el = e.target as HTMLTextAreaElement | null
    if (pendingImeLock && Date.now() <= pendingImeLock.expiresAt) {
      const snap = pendingImeLock
      snap.compositionEnded = true
      applyTextareaSnapshot(el, snap.text, snap.caret)
      return
    }
    pendingImeLock = null
    onTextareaLiveInput(e)
  }

  function onTextareaLiveInput(e: Event) {
    const el = e.target as HTMLTextAreaElement | null
    if (!el) return
    if (pendingImeLock) {
      if (Date.now() <= pendingImeLock.expiresAt && isCompositionEchoInput(e, pendingImeLock.compositionEnded)) {
        applyTextareaSnapshot(el, pendingImeLock.text, pendingImeLock.caret)
        return
      }
      pendingImeLock = null
    }
    const val = el.value
    if (val !== liveInputText.value) {
      liveInputText.value = val
      if (mentionDismissed.value) mentionDismissed.value = false
      if (mentionActiveIdx.value !== 0) mentionActiveIdx.value = 0
    }
    mentionCursor.value = typeof el.selectionStart === 'number' ? el.selectionStart : val.length
  }

  const mentionMatch = computed<{ start: number; end: number; query: string } | null>(() => {
    const text = liveInputText.value
    if (!text) return null
    const end = Math.max(0, Math.min(mentionCursor.value, text.length))
    const before = text.slice(0, end)
    if (before.lastIndexOf('@') === -1 && before.lastIndexOf('＠') === -1) return null
    if (isSlashCommand(text.trimStart())) return null
    if (isInsideCodeBeforeCursor(before)) return null
    const m = ACTIVE_MENTION_RE.exec(before)
    if (!m) return null
    const query = m[1] || ''
    const atStart = end - query.length - 1
    if (atStart < 0 || (text[atStart] !== '@' && text[atStart] !== '＠')) return null
    return { start: atStart, end, query: query.toLowerCase() }
  })

  const filteredMentionAgents = computed(() => {
    const shared = studio.isActiveThreadShared
    const isAdmin = auth.user?.role === 'admin'
    const allowed = auth.user?.allowedAgents
    const allowAll = !Array.isArray(allowed) || allowed.length === 0 || allowed.includes('*')
    const list = studio.agents.filter((a) => {
      if (a.enabled === false) return false
      if (shared) {
        if (a.backend === 'isolated' || a.id.startsWith('isolated-') || Boolean(a.sandboxId)) return false
        if (a.adminOnly && !isAdmin) return false
        if (!isAdmin && !allowAll && !allowed.includes(a.id)) return false
      }
      return true
    })
    const q = mentionMatch.value?.query || ''
    if (!q) return list
    return list.filter(
      (a) =>
        a.id.toLowerCase().includes(q) ||
        a.name.toLowerCase().includes(q) ||
        (a.specialty || '').toLowerCase().includes(q),
    )
  })

  const showMention = computed(
    () =>
      !drawerOpen.value &&
      !showSlash.value &&
      !mentionDismissed.value &&
      mentionMatch.value !== null &&
      filteredMentionAgents.value.length > 0,
  )

  watch(draft, (val) => {
    if (slashDismissed.value) slashDismissed.value = false
    if (slashActiveIdx.value !== 0) slashActiveIdx.value = 0
    if (mentionDismissed.value) mentionDismissed.value = false
    if (mentionActiveIdx.value !== 0) mentionActiveIdx.value = 0
    liveInputText.value = val
    const el = textareaEl.value
    mentionCursor.value = el && el.value === val && typeof el.selectionStart === 'number'
      ? el.selectionStart
      : val.length
    options.scheduleResize(val)
  })

  watch(
    () => filteredSlashCommands.value.length,
    (len) => {
      if (slashActiveIdx.value >= len) {
        slashActiveIdx.value = Math.max(0, len - 1)
      }
    },
  )

  watch(
    () => filteredMentionAgents.value.length,
    (len) => {
      if (mentionActiveIdx.value >= len) {
        mentionActiveIdx.value = Math.max(0, len - 1)
      }
    },
  )

  function pickSlash(name: string) {
    const text = `/${name} `
    applyTextareaSnapshot(textareaEl.value, text, text.length)
    textareaEl.value?.focus({ preventScroll: true })
  }

  function insertMention(agentId: string) {
    draft.value = `${draft.value.trimEnd()} @${agentId} `.trimStart()
    textareaEl.value?.focus()
  }

  function pickMention(agentId: string) {
    const m = mentionMatch.value
    if (!m) {
      insertMention(agentId)
      return
    }
    const source = liveInputText.value
    const before = source.slice(0, m.start)
    const after = source.slice(m.end)
    const inserted = `@${agentId} `
    const nextCaret = before.length + inserted.length
    const nextText = before + inserted + after.replace(/^\s+/, '')
    const el = textareaEl.value
    if (isImeComposing || (el && el.value !== draft.value)) {
      armImeLock(el, nextText, nextCaret, 350)
    }
    applyTextareaSnapshot(el, nextText, nextCaret)
    mentionDismissed.value = false
    void nextTick(() => {
      const field = textareaEl.value
      if (field) {
        if (field.value !== nextText) field.value = nextText
        field.focus({ preventScroll: true })
        field.setSelectionRange(nextCaret, nextCaret)
      }
    })
  }

  function triggerMentionFromMenu() {
    options.closeOpenMenu()
    const base = (liveInputText.value || draft.value).trimEnd()
    const nextText = base ? `${base} @` : '@'
    const nextCaret = nextText.length
    draft.value = nextText
    liveInputText.value = nextText
    mentionCursor.value = nextCaret
    mentionDismissed.value = false
    void nextTick(() => {
      const field = textareaEl.value
      if (field) {
        field.focus({ preventScroll: true })
        field.setSelectionRange(nextCaret, nextCaret)
      }
    })
  }

  return {
    slashAgentId,
    slashDismissed,
    slashActiveIdx,
    slashOpen,
    slashQuery,
    btwCommand,
    agendaCommand,
    slashInputHint,
    filteredSlashCommands,
    showSlash,
    liveInputText,
    mentionDismissed,
    mentionActiveIdx,
    mentionMatch,
    filteredMentionAgents,
    showMention,
    getIsImeComposing,
    clearImeLock,
    resetImeState,
    applyTextareaSnapshot,
    armImeLock,
    syncMentionCursor,
    onCompositionStart,
    onCompositionEnd,
    onTextareaLiveInput,
    pickSlash,
    pickMention,
    triggerMentionFromMenu,
    insertMention,
  }
}
