<script setup lang="ts">
import { useUiStore } from '@/stores/uiStore'
import type { UploadedFile } from '@/kernel/upload'
import type { QueueItem } from '@/kernel/types'
import QuickTools from './QuickTools.vue'
import DraftComposer from './DraftComposer.vue'
import ComposerMentionPalette from './ComposerMentionPalette.vue'
import { useI18n } from '@/i18n'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ArrowUp, BookmarkPlus, Check, ChevronDown, Ellipsis, FileText, Loader2, Paperclip, Plus, Square, X } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import UploadProgressBar from '@/components/UploadProgressBar.vue'
import { dispatchCommand } from '@/kernel/protocol'
import type { ScratchView } from '@/kernel/types'
import { scratchText, useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { vibrateTap } from '@/utils/touchHaptics'
import { isCoarsePointer, useAutoResizeTextarea } from '@/utils/useAutoResizeTextarea'
import { buildEffortChoices, effortColorFor, formatEffortLabel } from './composerEffort'
import AccountQuotaStatus from '@/components/AccountQuotaStatus.vue'
import type { ComposerOpenMenu } from './ComposerPopovers.vue'
import { formatFileSize, useComposerUpload } from './useComposerUpload'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'
import { shortcutTitle } from '@/shortcuts/preferences'

const ComposerPopovers = defineAsyncComponent(() => import('./ComposerPopovers.vue'))
const ComposerQueueDock = defineAsyncComponent(() => import('./ComposerQueueDock.vue'))
const DirectoryBar = defineAsyncComponent(() => import('./DirectoryBar.vue'))
const ComposerSlashPalette = defineAsyncComponent(() => import('./ComposerSlashPalette.vue'))

const { t: tr, locale } = useI18n()
const studio = useStudioStore()
const stage = useStageStore()
const scratch = useScratchStore()
const draft = ref('')
const drawerOpen = ref(false)
const stashing = ref(false)
const cardEl = ref<HTMLElement | null>(null)
const inserted = new Map<string, ScratchView>()
const sending = ref(false)
const textareaEl = ref<HTMLTextAreaElement | null>(null)
const shellEl = ref<HTMLElement | null>(null)
const composerWrapEl = ref<HTMLElement | null>(null)
const modelTriggerEl = ref<HTMLElement | null>(null)
const modelMenuStyle = ref<Record<string, string>>({})
const usageTrigger = ref<HTMLButtonElement | null>(null)
const mobilePlusTrigger = ref<HTMLButtonElement | null>(null)

const { scheduleResize, resetHeight } = useAutoResizeTextarea(textareaEl, 210)

const openMenu = ref<ComposerOpenMenu>(null)
const queueExpanded = ref(false)
const composerImpulse = ref<'idle' | 'sent' | 'queued'>('idle')
const queueCatchPulse = ref(false)
const modelUpdatedPulse = ref(false)
const zapPulseId = ref('')
const refreshPulse = ref(false)
let composerImpulseTimer: ReturnType<typeof setTimeout> | null = null
let queueCatchTimer: ReturnType<typeof setTimeout> | null = null
let modelPulseTimer: ReturnType<typeof setTimeout> | null = null
let effortCloseTimer: ReturnType<typeof setTimeout> | null = null
let zapPulseTimer: ReturnType<typeof setTimeout> | null = null
let refreshPulseTimer: ReturnType<typeof setTimeout> | null = null
let unregisterOverlayCloser: (() => void) | null = null
let unregisterShortcuts: (() => void)[] = []

const {
  resetUpload,
  uploading,
  uploadProgress,
  uploadingMeta,
  uploadedFiles,
  uploadInputEl,
  triggerUploadPicker,
  cancelUpload,
  handleUploadFiles,
  onUploadInputChange,
  onPaste,
  removeUploadedFile,
} = useComposerUpload({
  managed: true,
  getWorkspaceId: () => studio.activeWorkspace?.id,
  onError: (msg) => studio.setError(msg),
  beforeOpenPicker: () => {
    openMenu.value = null
  },
})

const draggingFiles = ref(false)

function onFileDrag(e: DragEvent) {
  const transfer = e.dataTransfer
  if (!transfer || !(transfer.types.includes('Files') || transfer.files.length)) return
  e.preventDefault()
  const accept = !uploading.value && !!studio.activeWorkspace
  if (e.type === 'drop') {
    draggingFiles.value = false
    if (accept) void handleUploadFiles(transfer.files)
    return
  }
  transfer.dropEffect = accept ? 'copy' : 'none'
  draggingFiles.value = accept
}

function onFileDragLeave(e: DragEvent) {
  if (e.relatedTarget instanceof Node && cardEl.value?.contains(e.relatedTarget)) return
  draggingFiles.value = false
}

function triggerComposerImpulse(mode: 'sent' | 'queued') {
  vibrateTap(mode === 'sent' ? 12 : 8)
  if (composerImpulseTimer) clearTimeout(composerImpulseTimer)
  const reset = composerImpulse.value !== 'idle'
  if (reset) {
    composerImpulse.value = 'idle'
    void nextTick(() => {
      composerImpulse.value = mode
    })
  } else {
    composerImpulse.value = mode
  }
  composerImpulseTimer = setTimeout(() => {
    composerImpulse.value = 'idle'
    composerImpulseTimer = null
  }, 540)
}

function triggerQueueCatch() {
  queueCatchPulse.value = false
  if (queueCatchTimer) clearTimeout(queueCatchTimer)
  void nextTick(() => {
    queueCatchPulse.value = true
    queueCatchTimer = setTimeout(() => {
      queueCatchPulse.value = false
      queueCatchTimer = null
    }, 420)
  })
}

function triggerModelPulse() {
  modelUpdatedPulse.value = false
  if (modelPulseTimer) clearTimeout(modelPulseTimer)
  void nextTick(() => {
    modelUpdatedPulse.value = true
    modelPulseTimer = setTimeout(() => {
      modelUpdatedPulse.value = false
      modelPulseTimer = null
    }, 520)
  })
}

const activeThread = computed(() => studio.activeThread)
const switchingAgentThreads = reactive(new Set<string>())
const switchingAgent = computed(() => switchingAgentThreads.has(activeThread.value?.id || ''))
const queueItems = computed(() => activeThread.value?.queue || [])
const meta = computed(() => studio.activeAgentMeta)
const isGroupThread = computed(() => activeThread.value?.kind === 'group')

const currentAgent = computed(() => {
  const id = activeThread.value?.agentId || studio.draftAgentId || studio.agents[0]?.id
  return (id ? studio.agentById.get(id) : null) || studio.agents[0] || null
})

const modelOption = computed(() =>
  meta.value?.configOptions?.find((o) => o.id === 'model' || o.category === 'model') || null,
)

const fastMode = computed(() => {
  if (isGroupThread.value) return
  const liveModel = modelOption.value?.currentValue
  if (liveModel && studio.selectedModel && liveModel !== studio.selectedModel) return
  const option = meta.value?.configOptions?.find(o => o.id === 'fast-mode')
  if (!option) return
  const thread = activeThread.value
  return ((thread ? thread.fastMode : studio.draftFastMode) || option.currentValue) === 'on'
})

async function toggleFastMode() {
  const next = fastMode.value ? 'off' : 'on'
  const thread = activeThread.value
  if (!thread) {
    studio.draftFastMode = next
    return
  }
  try {
    const { seq } = await dispatchCommand<{ seq: number }>('thread.update', {
      threadId: thread.id, fastMode: next,
    })
    await studio.syncThrough(seq)
  } catch (error) {
    studio.setError(error instanceof Error ? error.message : tr('切换高速模式失败'))
  }
}

const effortOption = computed(() => {
  const liveModel = modelOption.value?.currentValue
  if (liveModel && studio.selectedModel && liveModel !== studio.selectedModel) return null
  return meta.value?.configOptions?.find(
    (o) =>
      o.category === 'thought_level' ||
      o.id === 'thought_level' ||
      o.id === 'reasoning_effort' ||
      o.id === 'thinking_effort' ||
      o.id === 'effort',
  ) || null
})

const effortChoices = computed(() => buildEffortChoices(effortOption.value?.options))

const defaultModelValue = computed(() => currentAgent.value?.defaultModel || '')
const defaultEffortValue = computed(() => currentAgent.value?.defaultEffort || '')
const savingDefault = ref(false)

const currentModelValue = computed(() =>
  studio.selectedModel ||
  modelOption.value?.currentValue ||
  '',
)

const currentModelLabel = computed(() => {
  const val = currentModelValue.value
  const match = modelOption.value?.options?.find((m) => m.value === val)
  return match?.name || val || tr("默认模型")
})

const currentEffortValue = computed(() =>
  (activeThread.value ? activeThread.value.thinkingEffort : studio.draftThinkingEffort) ||
  currentAgent.value?.defaultEffort ||
  effortOption.value?.currentValue ||
  '',
)

const currentEffortLabel = computed(() => {
  const val = currentEffortValue.value
  if (!val) return ''
  const match = effortChoices.value.find((o) => o.value === val)
  return match?.label || formatEffortLabel(val)
})

const modeChoices = computed(() => {
  if (meta.value?.modes?.length) return meta.value.modes
  const opt = meta.value?.configOptions?.find((o) => o.id === 'mode' || o.category === 'mode')
  return opt?.options || []
})

const currentModeValue = computed(() =>
  activeThread.value?.mode || studio.draftMode || meta.value?.currentMode || modeChoices.value[0]?.value || '',
)

const currentAutoApprove = computed(() =>
  activeThread.value ? Boolean(activeThread.value.autoApprove) : Boolean(studio.draftAutoApprove),
)

// The right-hand controls (including Stop) stay available even during a run.
const canCompact = computed(() =>
  !drawerOpen.value && !studio.isMobile && !quotes.value.length && !draft.value && !uploadedFiles.value.length && !uploading.value &&
  !sending.value && !switchingAgent.value && !openMenu.value && !queueItems.value.length &&
  composerImpulse.value === 'idle',
)

watch(
  [() => currentAgent.value?.id, () => studio.activeWorkspace?.id, () => studio.selectedModel, () => studio.activeThreadId],
  ([aid]) => {
    if (aid) void studio.loadAgentMeta(aid)
  },
  { immediate: true },
)

const slashAgentId = computed(() => {
  const thread = activeThread.value
  if (thread?.kind === 'group' && thread.groupMembers?.length) return thread.groupHostId || thread.groupMembers[0]
  return currentAgent.value?.id || ''
})
const slashCommands = computed(() => studio.agentMetaFor(slashAgentId.value)?.commands || [])
const slashDismissed = ref(false)
const slashActiveIdx = ref(0)

const slashOpen = computed(() => !drawerOpen.value && !slashDismissed.value && /^\/[^\s/]*$/u.test(draft.value))
const slashQuery = computed(() => slashOpen.value ? draft.value.slice(1).toLowerCase() : '')
const agendaCommand = computed(() => {
  if (quotes.value.length || uploadedFiles.value.length) return
  const match = /^\/(日程|agenda)\s+([\s\S]*)$/i.exec(draft.value)
  if (match && !slashCommands.value.some(command => command.name.toLowerCase() === match[1].toLowerCase())) return match[2].trim()
})
const slashInputHint = computed(() => {
  if (agendaCommand.value !== undefined) return tr('回车预览日程，保存后生效')
  if (slashOpen.value && draft.value === '/' && !slashCommands.value.length) {
    return studio.probingAgent ? tr('正在获取命令…') : tr('未获取到命令列表，仍可直接输入 /命令')
  }
  const name = /^\/(\S+)[ \t]+$/.exec(draft.value)?.[1]
  return name && slashCommands.value.find(command => command.name === name)?.inputHint
})

watch([slashOpen, slashAgentId, () => studio.activeThreadId], ([open, id, threadId]) => {
  if (open && id) void studio.loadAgentMeta(id, Boolean(threadId && studio.agentMetaFor(id)))
})

const filteredSlashCommands = computed(() => {
  const q = slashQuery.value
  const list = slashCommands.value
  if (!q) return list
  const matches = list.filter(
    (c) => c.name.toLowerCase().includes(q) || (c.description || '').toLowerCase().includes(q),
  )
  const rank = (name: string) => name === q ? 0 : name.startsWith(q) ? 1 : 2
  return matches.sort((left, right) => rank(left.name.toLowerCase()) - rank(right.name.toLowerCase()))
})

const showSlash = computed(() => slashOpen.value && filteredSlashCommands.value.length > 0)

function isSlashCommand(text: string) {
  return /^\/[\p{L}\p{N}_-][\p{L}\p{N}_:-]*(?:\s|$)/u.test(text)
}

const liveInputText = ref('')
const mentionCursor = ref(0)
const mentionDismissed = ref(false)
const mentionActiveIdx = ref(0)
let isImeComposing = false
let pendingImeLock: { text: string; caret: number; expiresAt: number; compositionEnded: boolean } | null = null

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
    mentionCursor.value = typeof el.selectionStart === 'number' ? el.selectionStart : el.value.length
  } else {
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

function isCompositionEchoInput(e: Event, compositionEnded: boolean): boolean {
  if (typeof InputEvent === 'undefined' || !(e instanceof InputEvent)) {
    // Before our compositionend runs, Vue v-model dispatches a plain Event('input')
    // inside its built-in compositionend handler.
    return !compositionEnded
  }
  if (e.isComposing) return true
  return (e.inputType || '').toLowerCase().includes('composition')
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

function isInsideCodeBeforeCursor(before: string): boolean {
  if ((before.match(/```/g)?.length || 0) % 2 === 1) return true
  const outsideFences = before.replace(/```[\s\S]*?```/g, ' ')
  const currentLine = outsideFences.slice(outsideFences.lastIndexOf('\n') + 1)
  return (currentLine.match(/`/g)?.length || 0) % 2 === 1
}

// Aligned with backend isDisallowedBeforeMention: ASCII '@' or full-width '＠'
// triggers whenever not preceded by an email/identifier char or another '@'.
const ACTIVE_MENTION_RE = /(?:^|[^A-Za-z0-9._%+\-@＠])[@＠]([^\s@＠`"'.,;:!?，。：；！？、/()（）[\]【】]*)$/

const mentionMatch = computed<{ start: number; end: number; query: string } | null>(() => {
  const text = liveInputText.value
  if (isSlashCommand(text.trimStart())) return null
  const end = Math.max(0, Math.min(mentionCursor.value, text.length))
  const before = text.slice(0, end)
  if (isInsideCodeBeforeCursor(before)) return null
  const m = ACTIVE_MENTION_RE.exec(before)
  if (!m) return null
  const query = m[1] || ''
  const atStart = end - query.length - 1
  if (atStart < 0 || (text[atStart] !== '@' && text[atStart] !== '＠')) return null
  return { start: atStart, end, query: query.toLowerCase() }
})

const filteredMentionAgents = computed(() => {
  const list = studio.agents.filter((a) => a.enabled !== false)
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
watch(
  [() => studio.isMobile, () => studio.activeThreadId, () => currentAgent.value?.id],
  () => {
    openMenu.value = null
  },
)

const ui = useUiStore()
type Quote = { text: string; source: string }
type Pending = { text: string; files: UploadedFile[]; quotes: Quote[]; caret: number; sources: ScratchView[] }
const pending = new Map<string, Pending>()
const quotes = ref<Quote[]>([])
const composerKey = computed(() => studio.activeThreadId || 'new:' + (studio.activeWorkspace?.id || ''))
function remember(key: string, value: Pending) {
  if (value.text || value.files.length || value.quotes.length) {
    pending.set(key, value)
    ui.pendingThreads.add(key)
  } else {
    pending.delete(key)
    ui.pendingThreads.delete(key)
  }
}
watch([composerKey, () => studio.sessionEpoch], ([key, epoch], [old, prior]) => {
  const input = textareaEl.value
  if (epoch !== prior) {
    pending.clear()
    ui.pendingThreads.clear()
  } else {
    remember(old, { text: draft.value, files: uploadedFiles.value, quotes: quotes.value,
      caret: input?.selectionStart ?? draft.value.length, sources: [...inserted.values()] })
  }
  const saved = pending.get(key)
  pending.delete(key)
  ui.pendingThreads.delete(key)
  drawerOpen.value = queueExpanded.value = false
  pendingImeLock = null
  isImeComposing = false
  resetUpload()
  inserted.clear()
  applyTextareaSnapshot(input, saved?.text || '', saved?.caret ?? 0)
  quotes.value = saved?.quotes || []
  uploadedFiles.value = saved?.files || []
  for (const sc of saved?.sources || []) inserted.set(sc.id, sc)
  void nextTick(() => {
    if (key === composerKey.value && saved) input?.setSelectionRange(saved.caret, saved.caret)
  })
}, { flush: 'sync' })

watch(() => ui.editRecovery, value => {
  if (!value || value.threadId !== studio.activeThreadId) return
  draft.value = [value.content, draft.value].filter(Boolean).join('\n\n')
  ui.editRecovery = null
}, { flush: 'sync' })

function locateQuote(q: Quote) {
  const source = document.querySelector<HTMLElement>(`[data-turn-id="${CSS.escape(q.source)}"]`)
  if (source) source.scrollIntoView({ block: 'center' })
  else studio.setError(tr('来源不可用'))
}
function detach(file: UploadedFile) {
  const key = composerKey.value
  removeUploadedFile(file.path)
  restoreChatFocus()
  scratch.flash(tr('已移除附件'), async () => {
    if (key !== composerKey.value) throw new Error()
    if (!uploadedFiles.value.some(f => f.path === file.path)) uploadedFiles.value.push(file)
  })
}
watch(() => stage.activeSpoke, () => { drawerOpen.value = false })
watch(draft, value => {
  for (const [id, sc] of inserted) {
    if (!value.includes(scratchText(sc))) inserted.delete(id)
  }
}, { flush: 'sync' })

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
  scheduleResize(val)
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

watch(
  () => studio.quoteInsert,
  (q) => {
    if (q) {
      drawerOpen.value = false
      quotes.value.push({ text: q, source: ui.quoteSource })
      ui.quoteSource = ''
      studio.quoteInsert = ''
      void nextTick(() => {
        scheduleResize(draft.value)
        textareaEl.value?.focus()
      })
    }
  },
)

watch(() => scratch.dialogueInsert, (item) => {
  if (!item) return
  scratch.dialogueInsert = null
  insertDraft(item, false)
})

// Track the anchor only while open. The dialogue can resize independently of the window.
watch(openMenu, (menu, _, onCleanup) => {
  const wrap = composerWrapEl.value
  const trigger = modelTriggerEl.value
  if (menu !== 'model' || !wrap || !trigger) return

  const sync = () => {
    const rect = wrap.getBoundingClientRect()
    modelMenuStyle.value = {
      '--model-anchor': `${trigger.getBoundingClientRect().left - rect.left}px`,
      // Leave the menu gap (8px) and a 16px viewport inset above the composer.
      '--model-space': `${Math.max(0, rect.top - 24)}px`,
    }
  }
  sync()
  const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(sync)
  observer?.observe(wrap)
  observer?.observe(trigger)
  window.addEventListener('resize', sync)
  onCleanup(() => {
    observer?.disconnect()
    window.removeEventListener('resize', sync)
  })
})

function toggleMenu(menu: Exclude<ComposerOpenMenu, null>) {
  openMenu.value = openMenu.value === menu ? null : menu
}

function restoreChatFocus() {
  if (!studio.isMobile && !drawerOpen.value) {
    textareaEl.value?.focus({ preventScroll: true })
  }
}

// Keep clicks on card blank areas, button gaps, or disabled buttons from blurring
// the composer into compact mode; keep enabled buttons in the focus chain on press.
function keepComposerFocus(e: MouseEvent) {
  if (studio.isMobile || e.button !== 0 || !(e.target instanceof Element)) return
  if (e.target.closest('textarea, input, [contenteditable]')) return
  const button = e.target.closest('button')
  if (button) {
    e.preventDefault()
    if (!button.disabled) {
      if (document.activeElement !== button) button.focus({ preventScroll: true })
    } else if (!cardEl.value?.contains(document.activeElement)) {
      textareaEl.value?.focus({ preventScroll: true })
    }
    return
  }
  e.preventDefault()
  const editor = textareaEl.value
  if (editor && document.activeElement !== editor) {
    editor.focus({ preventScroll: true })
  }
}

let dismissListenersBound = false

function onDocPointerDown(e: Event) {
  if (!openMenu.value) return
  const target = e.target as Element
  if ((openMenu.value === 'usage' || openMenu.value === 'quota') && !target.closest('.usage-menu,.usage-trigger,.account-quota-trigger')) {
    openMenu.value = null
  } else if (openMenu.value === 'mobile-tools' && !target.closest('.mobile-tools-menu,.mobile-plus-btn')) {
    openMenu.value = null
  } else if (target.closest('.nearby')) {
    return
  } else if (shellEl.value && !shellEl.value.contains(e.target as Node)) {
    openMenu.value = null
  }
}

function onDocKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && openMenu.value) {
    const menu = openMenu.value
    openMenu.value = null
    if (menu === 'usage') usageTrigger.value?.focus({ preventScroll: true })
    else if (menu === 'mobile-tools') mobilePlusTrigger.value?.focus({ preventScroll: true })
    else restoreChatFocus()
  }
}

function setDismissListeners(active: boolean) {
  if (active === dismissListenersBound || typeof document === 'undefined') return
  dismissListenersBound = active
  if (active) {
    document.addEventListener('pointerdown', onDocPointerDown)
    document.addEventListener('keydown', onDocKeydown)
  } else {
    document.removeEventListener('pointerdown', onDocPointerDown)
    document.removeEventListener('keydown', onDocKeydown)
  }
}

watch(openMenu, (menu) => {
  setDismissListeners(menu !== null)
})

onMounted(() => {
  const input = textareaEl.value
  unregisterShortcuts = [
    registerCommand('composer.send', () => submit(false), input),
    registerCommand('composer.stash', () => stashDraftToScratch(), input),
    registerCommand('composer.agent', () => { if (!isGroupThread.value) toggleMenu('agent') }),
    registerCommand('composer.model', () => { if (!isGroupThread.value) toggleMenu('model') }),
    registerCommand('composer.queue', () => { if (queueItems.value.length) queueExpanded.value = !queueExpanded.value }),
  ]
  unregisterOverlayCloser = registerNativeOverlayCloser(() => {
    if (drawerOpen.value) {
      drawerOpen.value = false
      return true
    }
    if (openMenu.value) {
      openMenu.value = null
      return true
    }
    if (showSlash.value) {
      slashDismissed.value = true
      return true
    }
    if (showMention.value) {
      mentionDismissed.value = true
      return true
    }
    return false
  })
})

onBeforeUnmount(() => {
  unregisterShortcuts.forEach(unregister => unregister())
  unregisterShortcuts = []
  setDismissListeners(false)
  unregisterOverlayCloser?.()
  unregisterOverlayCloser = null
  cancelUpload()
  if (composerImpulseTimer) clearTimeout(composerImpulseTimer)
  if (queueCatchTimer) clearTimeout(queueCatchTimer)
  if (modelPulseTimer) clearTimeout(modelPulseTimer)
  if (effortCloseTimer) clearTimeout(effortCloseTimer)
  if (zapPulseTimer) clearTimeout(zapPulseTimer)
  if (refreshPulseTimer) clearTimeout(refreshPulseTimer)
})

const hasDraftText = computed(() => (liveInputText.value || draft.value).trim().length > 0)
const hasPayload = computed(() => hasDraftText.value || uploadedFiles.value.length > 0 || quotes.value.length > 0)

async function submit(interrupt = false) {
  drawerOpen.value = false
  const el = textareaEl.value
  const liveRaw = el ? el.value : liveInputText.value
  const hadUncommittedIme = isImeComposing || Boolean(el && el.value !== draft.value)
  const originalDraft = liveRaw || draft.value
  const key = composerKey.value
  const included = quotes.value
  const text = (included.map(q => q.text).join('') + originalDraft).trim()
  const workspace = studio.activeWorkspace?.id
  const epoch = studio.sessionEpoch
  const files = uploadedFiles.value.slice()
  if ((!text && files.length === 0) || sending.value || uploading.value || switchingAgent.value) return
  if (agendaCommand.value !== undefined && draft.value === originalDraft) {
    stage.openSchedule({
      text: agendaCommand.value,
      source: { kind: 'thread', ref: studio.activeThreadId, workspaceId: workspace },
    }, studio.isMobile)
    applyTextareaSnapshot(el, '', 0)
    resetHeight()
    return
  }
  const wasRunning = Boolean(activeThread.value?.running)
  sending.value = true
  if (hadUncommittedIme) {
    armImeLock(el, '', 0, 400)
  } else {
    pendingImeLock = null
    isImeComposing = false
  }
  const used = [...inserted.values()].filter(sc => originalDraft.includes(scratchText(sc)))
  applyTextareaSnapshot(el, '', 0)
  uploadedFiles.value = []
  quotes.value = []
  resetHeight()
  triggerComposerImpulse(wasRunning ? 'queued' : 'sent')
  if (wasRunning) {
    triggerQueueCatch()
  }

  let finalMessage = text
  if (files.length > 0) {
    const fileListMd = files.map((f) => `- \`${f.path}\``).join('\n')
    if (isSlashCommand(text)) {
      finalMessage = `${text}\n\n${tr("请查看我刚上传的文件：\n{0}", [fileListMd])}`
    } else {
      finalMessage = text
        ? tr("[已上传文件]\n{0}\n\n{1}", [fileListMd, text])
        : tr("请查看我刚上传的文件：\n{0}", [fileListMd])
    }
  }

  try {
    await studio.sendMessage(finalMessage, interrupt)
    if (epoch === studio.sessionEpoch && used.length) void scratch.markUsed(used)
  } catch {
    if (epoch !== studio.sessionEpoch) return
    if (composerKey.value !== key && !key.startsWith('new:')) {
      const current = pending.get(key)
      remember(key, { text: [originalDraft, current?.text].filter(Boolean).join('\n'), caret: originalDraft.length,
        files: [...files, ...current?.files || []], quotes: [...included, ...current?.quotes || []],
        sources: [...used, ...current?.sources || []] })
      return
    }
    quotes.value = [...included, ...quotes.value]
    pendingImeLock = null
    for (const sc of used) inserted.set(sc.id, sc)
    draft.value = [originalDraft, draft.value].filter(Boolean).join('\n')
    if (studio.activeWorkspace?.id === workspace) uploadedFiles.value = [...files, ...uploadedFiles.value]
    void nextTick(() => scheduleResize(draft.value))
  } finally {
    sending.value = false
  }
}

function onKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'ArrowUp' && !hasPayload.value && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
    const last = [...studio.activeTurns].reverse().find(t => t.role === 'user')
    if (last?.content) {
      e.preventDefault()
      applyTextareaSnapshot(textareaEl.value, last.content, last.content.length)
      return
    }
  }
  if (slashOpen.value && e.key === 'Escape') {
    e.preventDefault()
    slashDismissed.value = true
    return
  }
  if (showSlash.value) {
    const len = filteredSlashCommands.value.length
    if (e.key === 'ArrowDown' && len > 0) {
      e.preventDefault()
      slashActiveIdx.value = (slashActiveIdx.value + 1) % len
      return
    }
    if (e.key === 'ArrowUp' && len > 0) {
      e.preventDefault()
      slashActiveIdx.value = (slashActiveIdx.value - 1 + len) % len
      return
    }
    if ((e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) && len > 0) {
      const picked = filteredSlashCommands.value[slashActiveIdx.value]
      if (picked) {
        e.preventDefault()
        if (e.key === 'Enter' && draft.value === `/${picked.name}` && !picked.inputHint && !isCoarsePointer()) {
          void submit(false)
        } else {
          pickSlash(picked.name)
        }
        return
      }
    }
  }
  if (showMention.value) {
    const len = filteredMentionAgents.value.length
    if (e.key === 'ArrowDown' && len > 0) {
      e.preventDefault()
      mentionActiveIdx.value = (mentionActiveIdx.value + 1) % len
      return
    }
    if (e.key === 'ArrowUp' && len > 0) {
      e.preventDefault()
      mentionActiveIdx.value = (mentionActiveIdx.value - 1 + len) % len
      return
    }
    if (e.key === 'Escape') {
      e.preventDefault()
      mentionDismissed.value = true
      return
    }
    if ((e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) && len > 0) {
      const picked = filteredMentionAgents.value[mentionActiveIdx.value]
      if (picked) {
        e.preventDefault()
        pickMention(picked.id)
        return
      }
    }
  }
  if (e.key === 'Enter' && !e.shiftKey && isCoarsePointer()) return
  runLocalShortcut(e, 'composer')
}

function onShellKeydown(e: KeyboardEvent) {
  if (e.target === textareaEl.value) return
  runLocalShortcut(e, 'composer')
}

function pickSlash(name: string) {
  const text = `/${name} `
  applyTextareaSnapshot(textareaEl.value, text, text.length)
  textareaEl.value?.focus({ preventScroll: true })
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
  openMenu.value = null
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

function insertMention(agentId: string) {
  draft.value = `${draft.value.trimEnd()} @${agentId} `.trimStart()
  textareaEl.value?.focus()
}

function toggleDrawer() {
  openMenu.value = null
  drawerOpen.value = !drawerOpen.value
  if (studio.isMobile) textareaEl.value?.blur()
}

function insertDraft(item: ScratchView, append: boolean) {
  const el = textareaEl.value
  const before = draft.value
  const pos = append ? before.length : el?.selectionStart ?? before.length
  const text = scratchText(item)
  const addition = pos === before.length && pos > 0 ? '\n\n' + text : text
  pendingImeLock = null
  applyTextareaSnapshot(el, before.slice(0, pos) + addition + before.slice(pos), pos + addition.length)
  if (item.status === 'open') inserted.set(item.id, { ...item })
  drawerOpen.value = append
  if (!append) void nextTick(() => el?.focus({ preventScroll: true }))
}

async function stashDraftToScratch() {
  const raw = textareaEl.value?.value ?? draft.value
  if (!raw.trim() || stashing.value || isImeComposing) return
  const epoch = studio.sessionEpoch
  const thread = studio.activeThreadId
  openMenu.value = null
  drawerOpen.value = false
  stashing.value = true
  textareaEl.value?.focus({ preventScroll: true })
  try {
    const item = await scratch.addScratch({ content: raw, sourceKind: 'thread', sourceRef: thread })
    if (!item || epoch !== studio.sessionEpoch || studio.activeThreadId !== thread) return
    if (draft.value === raw && textareaEl.value?.value === raw) {
      applyTextareaSnapshot(textareaEl.value, '', 0)
      resetHeight()
      scratch.flash(tr('已存入随记'), async () => {
        if (!textareaEl.value || studio.activeThreadId !== thread) throw new Error()
        const saved = scratch.openScratches.find(sc => sc.id === item.id)
        if (saved && scratchText(saved) !== raw.trim()) throw new Error()
        applyTextareaSnapshot(textareaEl.value, raw + (draft.value ? '\n\n' + draft.value : ''), raw.length)
        textareaEl.value.focus({ preventScroll: true })
        await dispatchCommand('scratch.delete', { id: item.id })
      })
    }
  } catch {
    if (epoch === studio.sessionEpoch) studio.setError(tr('保存失败'))
  } finally {
    stashing.value = false
  }
}

async function cancelTurn() {
  if (!activeThread.value) return
  await dispatchCommand('thread.cancel', { threadId: activeThread.value.id })
}

watch(
  () => [activeThread.value?.id, queueItems.value.length] as const,
  ([id, len], [prevId, prevLen]) => {
    if (len === 0 || id !== prevId) {
      queueExpanded.value = false
    }
    if (id === prevId && len > (prevLen || 0)) {
      triggerQueueCatch()
    }
  },
)

const pendingDirectory = computed(() => {
  const thread = activeThread.value
  const item = queueItems.value[0]
  if (!thread?.directory || !item || item.accessId || item.isolatedTargets?.length !== 1 ||
      item.isolatedTargets[0] !== thread.directory.agent) return
  return { threadId: thread.id, accessId: thread.directory.id, itemId: item.id, content: item.content }
})

async function confirmDirectory() {
  const request = pendingDirectory.value
  if (!request) return
  try {
    await dispatchCommand('thread.directory.confirm', request)
  } catch {
    studio.setError(tr('队列已变化，请重新操作'))
  }
}

async function reviseQueue(itemId: string, value: string | number, expected: QueueItem[]) {
  const threadId = activeThread.value?.id
  if (!threadId) return
  try {
    await dispatchCommand('thread.queue.revise', {
      threadId, itemId, expected,
      ...(typeof value === 'string' ? { content: value } : { position: value }),
    })
  } catch (error) {
    studio.setError(error instanceof Error && error.message ? error.message : tr('队列已变化，请重新操作'))
  }
}

async function clearQueue() {
  if (!activeThread.value) return
  const threadId = activeThread.value.id
  const epoch = studio.sessionEpoch
  const { seq } = await dispatchCommand<{ seq?: number }>('thread.queue.clear', { threadId })
  if (!seq || epoch !== studio.sessionEpoch) return
  scratch.flash(tr('队列已清空'), async () => {
    const { review } = await dispatchCommand<{ review?: QueueItem[] }>('thread.queue.undo', { threadId, seq })
    if (!review?.length || epoch !== studio.sessionEpoch) return
    const restored = review.map(item => item.content).join('\n\n')
    if (studio.activeThreadId === threadId) draft.value = [draft.value, restored].filter(Boolean).join('\n\n')
    else {
      const prior = pending.get(threadId) || { text: '', files: [], quotes: [], caret: 0, sources: [] }
      remember(threadId, { ...prior, text: [prior.text, restored].filter(Boolean).join('\n\n') })
    }
    scratch.flash(tr('队列已变化，内容已放回原会话输入框'))
  })
}

async function prioritizeQueueItem(itemId: string, interrupt = false) {
  if (!activeThread.value || !itemId) return
  if (interrupt) {
    zapPulseId.value = itemId
    if (zapPulseTimer) clearTimeout(zapPulseTimer)
    zapPulseTimer = setTimeout(() => {
      zapPulseId.value = ''
      zapPulseTimer = null
    }, 340)
  }
  triggerQueueCatch()
  await dispatchCommand('thread.queue.prioritize', {
    threadId: activeThread.value.id,
    itemId,
    interrupt,
  })
}

async function removeQueueItem(itemId: string) {
  if (!activeThread.value || !itemId) return
  await dispatchCommand('thread.queue.remove', {
    threadId: activeThread.value.id,
    itemId,
  })
}

async function selectAgent(agentId: string) {
  if (switchingAgent.value) return
  openMenu.value = null
  restoreChatFocus()
  const pref = studio.getAgentPref(agentId)
  const nextAgent = studio.agentById.get(agentId)
  const config = {
    model: nextAgent?.defaultModel || '',
    mode: pref.mode || '',
    thinkingEffort: nextAgent?.defaultEffort || '',
  }
  const thread = activeThread.value
  if (!thread) {
    studio.draftAgentId = agentId
    studio.draftModel = ''
    studio.draftMode = config.mode
    studio.draftFastMode = undefined
    studio.draftThinkingEffort = ''
    studio.rememberAgentConfig(agentId, { mode: config.mode })
    return
  }
  if (thread.agentId === agentId) return

  switchingAgentThreads.add(thread.id)
  try {
    const { seq } = await dispatchCommand<{ seq: number }>('thread.update', {
      threadId: thread.id,
      agentId,
      model: config.model,
      mode: config.mode,
      thinkingEffort: config.thinkingEffort,
    })
    await studio.syncThrough(seq)
    if (activeThread.value?.id === thread.id && activeThread.value.agentId === agentId) {
      studio.rememberAgentConfig(agentId, { mode: config.mode })
    }
  } catch (error) {
    studio.setError(error instanceof Error && error.message ? error.message : tr("切换 Agent 失败"))
  } finally {
    switchingAgentThreads.delete(thread.id)
  }
}

async function selectModel(model: string) {
  triggerModelPulse()
  if (!activeThread.value) {
    studio.draftModel = model
    return
  }
  activeThread.value.model = model
  await dispatchCommand('thread.update', {
    threadId: activeThread.value.id,
    model,
  })
}

async function toggleDefaultModel(model: string) {
  const ag = currentAgent.value
  if (!ag || savingDefault.value) return
  const next = ag.defaultModel === model ? '' : model
  vibrateTap(8)
  savingDefault.value = true
  try {
    await studio.setAgentDefaults(ag.id, { defaultModel: next })
    if (!activeThread.value) {
      studio.draftModel = ''
    }
    triggerModelPulse()
  } catch (error) {
    studio.setError(error instanceof Error && error.message ? error.message : tr("保存默认设定失败"))
  } finally {
    savingDefault.value = false
  }
}

async function selectThinkingEffort(thinkingEffort: string, opts: { autoClose?: boolean } = {}) {
  const { autoClose = true } = opts
  vibrateTap(8)
  triggerModelPulse()
  if (activeThread.value) {
    activeThread.value.thinkingEffort = thinkingEffort
    void dispatchCommand('thread.update', {
      threadId: activeThread.value.id,
      thinkingEffort,
    })
  } else {
    studio.draftThinkingEffort = thinkingEffort
  }
  if (effortCloseTimer) {
    clearTimeout(effortCloseTimer)
    effortCloseTimer = null
  }
  if (autoClose) {
    effortCloseTimer = setTimeout(() => {
      if (openMenu.value === 'model') {
        const active = document.activeElement
        const shouldRestore = !active || active === document.body || Boolean(composerWrapEl.value?.contains(active))
        openMenu.value = null
        if (shouldRestore) restoreChatFocus()
      }
      effortCloseTimer = null
    }, 460)
  }
}

async function toggleDefaultEffort(effort: string) {
  const ag = currentAgent.value
  if (!ag || savingDefault.value) return
  const next = ag.defaultEffort === effort ? '' : effort
  vibrateTap(8)
  savingDefault.value = true
  try {
    await studio.setAgentDefaults(ag.id, { defaultEffort: next })
    if (!activeThread.value) {
      studio.draftThinkingEffort = ''
    }
    triggerModelPulse()
  } catch (error) {
    studio.setError(error instanceof Error && error.message ? error.message : tr("保存默认设定失败"))
  } finally {
    savingDefault.value = false
  }
}

async function selectMode(mode: string) {
  if (currentAgent.value) {
    studio.rememberAgentConfig(currentAgent.value.id, { mode })
  }
  if (!activeThread.value) return
  await dispatchCommand('thread.update', {
    threadId: activeThread.value.id,
    mode,
  })
}

async function toggleAutoApprove() {
  const next = !currentAutoApprove.value
  if (currentAgent.value) {
    studio.rememberAgentConfig(currentAgent.value.id, { autoApprove: next })
  }
  if (!activeThread.value) return
  await dispatchCommand('thread.update', {
    threadId: activeThread.value.id,
    autoApprove: next,
  })
}

function refreshModelOptions() {
  refreshPulse.value = false
  if (refreshPulseTimer) clearTimeout(refreshPulseTimer)
  void nextTick(() => {
    refreshPulse.value = true
    refreshPulseTimer = setTimeout(() => {
      refreshPulse.value = false
      refreshPulseTimer = null
    }, 520)
  })
  if (currentAgent.value) {
    void studio.loadAgentMeta(currentAgent.value.id, true)
  }
}


</script>

<template>
  <div ref="shellEl" class="composer-shell" @keydown="onShellKeydown">
    <!-- Subtle canvas-matched bottom lip feather (zero pre-blur so scrolled content refracts
         cleanly into ComposerCard's Kyant lens with zero redundant full-width blur pass) -->
    <div class="composer-glass-veil" aria-hidden="true">
      <span class="veil-tint" />
    </div>

    <div class="composer-inner">
      <div v-if="activeThread?.running && activeThread.guestPhase" class="hint" role="status">
        {{ tr(activeThread.guestPhase) }}
      </div>
      <div v-if="activeThread?.pendingWrite && (!activeThread.running || !activeThread.directory)" class="hint" role="status">
        {{ tr(activeThread.writeNotice || '正在确认容器已停止并保存快照，目录暂不可写。') }}
      </div>
      <DirectoryBar
        v-if="activeThread?.directory"
        :key="activeThread.directory.id"
        :thread-id="activeThread.id"
        :access="activeThread.directory"
        :running="!!(activeThread.running || activeThread.pendingWrite)"
      />
      <div v-if="pendingDirectory" class="directory-confirm">
        <div>{{ tr('这条消息在目录授权前排队，请确认发送范围。') }}</div>
        <bdi>{{ pendingDirectory.content }}</bdi>
        <button type="button" class="btn" @click="confirmDirectory">{{ tr('按当前目录授权发送') }}</button>
      </div>
      <ComposerQueueDock
        v-if="queueItems.length > 0"
        v-model:expanded="queueExpanded"
        :items="queueItems"
        :running="Boolean(activeThread?.running)"
        :catch-pulse="queueCatchPulse"
        :zap-pulse-id="zapPulseId"
        @revise="reviseQueue"
        @prioritize="prioritizeQueueItem"
        @remove="removeQueueItem"
        @clear="clearQueue"
      />

      <ComposerSlashPalette
        v-if="showSlash"
        v-model:active-idx="slashActiveIdx"
        :commands="filteredSlashCommands"
        :agent-name="studio.agentById.get(slashAgentId)?.name"
        :query="slashQuery"
        @pick="pickSlash"
      />
      <ComposerMentionPalette
        v-if="showMention"
        v-model:active-idx="mentionActiveIdx"
        :agents="filteredMentionAgents"
        :query="mentionMatch?.query || ''"
        @pick="pickMention"
      />

      <!-- Non-filtered wrapper so popovers sit OUTSIDE .composer-card's backdrop-filter root
           and genuinely blur chat text behind them into real frosted glass! -->
      <button v-if="currentAgent && studio.agentAuthNeeded[currentAgent.id]"
        type="button" class="quiet-trigger composer-agent-login"
        @click="studio.settingsAgentAuthId = currentAgent.id; studio.settingsOpen = true"> {{ tr("登录") }} {{ currentAgent.name }}
      </button>
      <div ref="composerWrapEl" class="composer-card-wrap">
        <DraftComposer v-if="drawerOpen" @close="drawerOpen = false" @insert="insertDraft" />
        <ComposerPopovers
          v-if="openMenu !== null"
          :open-menu="openMenu"
          :is-mobile="studio.isMobile"
          :is-group-thread="isGroupThread"
          :group-members="activeThread?.groupMembers || []"
          :scratch-count="scratch.openCount"
          :agents="studio.agents"
          :current-agent="currentAgent"
          :switching-agent="switchingAgent"
          :model-option="modelOption"
          :current-model-value="currentModelValue"
          :default-model-value="defaultModelValue"
          :fast-mode="fastMode"
          @toggle-fast-mode="toggleFastMode"
          :effort-choices="effortChoices"
          :current-effort-value="currentEffortValue"
          :default-effort-value="defaultEffortValue"
          :saving-default="savingDefault"
          :mode-choices="modeChoices"
          :current-mode-value="currentModeValue"
          :current-auto-approve="currentAutoApprove"
          :probing-agent="studio.probingAgent"
          :refresh-pulse="refreshPulse"
          :model-menu-style="modelMenuStyle"
          :uploading="uploading"
          @select-agent="selectAgent"
          @select-model="selectModel"
          @toggle-default-model="toggleDefaultModel"
          @select-effort="selectThinkingEffort"
          @toggle-default-effort="toggleDefaultEffort"
          @select-mode="selectMode"
          @toggle-auto-approve="toggleAutoApprove"
          @refresh-models="refreshModelOptions"
          @trigger-upload="triggerUploadPicker"
          @open-draft="toggleDrawer()"
          @practice="openMenu = null; stage.practiceSeed = {
            workspaceId: activeThread?.workspaceId || studio.activeWorkspaceId, threadId: activeThread?.id
          }"
          @trigger-mention="triggerMentionFromMenu"
          @mention-member="openMenu = null; insertMention($event)"
          @close="openMenu = null; (studio.isMobile ? mobilePlusTrigger : usageTrigger)?.focus({ preventScroll: true })"
        />

        <div
          ref="cardEl"
          class="composer-card"
          :class="{
            'can-compact': canCompact && !draggingFiles,
            'dragging-files': draggingFiles,
            'impulse-sent': composerImpulse === 'sent',
            'impulse-queued': composerImpulse === 'queued',
          }"
          @dragenter="onFileDrag"
          @dragover="onFileDrag"
          @dragleave="onFileDragLeave"
          @drop="onFileDrag"
          @pointerdown="keepComposerFocus"
          @mousedown="keepComposerFocus"
        >
          <span v-if="composerImpulse !== 'idle'" class="composer-impulse-sweep" :class="composerImpulse" aria-hidden="true" />
          <UploadProgressBar
            v-if="uploading && uploadProgress"
            :progress="uploadProgress"
            :file-count="uploadingMeta.count"
            :file-name="uploadingMeta.firstName"
            @cancel="cancelUpload"
          />

          <div v-if="quotes.length" class="quotes">
            <div v-for="(q, i) in quotes" :key="i" class="quote-chip">
              <button type="button" :disabled="!q.source" :title="q.text" @click="locateQuote(q)">{{ q.text }}</button>
              <button type="button" :aria-label="tr('移除引用')" @click="quotes.splice(i, 1)"><X :size="14" /></button>
            </div>
          </div>
          <div v-if="uploadedFiles.length" class="attach-bar">
            <div v-for="f in uploadedFiles" :key="f.path" class="attach-chip">
              <FileText :size="12" class="attach-ic" />
              <button type="button" class="attach-name" :title="f.path" @click="studio.openFile(f.path)">{{ f.name }}</button>
              <span class="attach-size mono">{{ formatFileSize(f.size) }}</span>
              <button type="button" class="attach-rm" :title="tr('移除附件')" @click="detach(f)">
                <X :size="11" />
              </button>
            </div>
          </div>

          <div v-if="!drawerOpen && slashInputHint" class="slash-input-hint" role="status">{{ slashInputHint }}</div>
          <textarea
            ref="textareaEl"
            v-model="draft"
            rows="1"
            class="composer-input" :class="{ 'has-room': isGroupThread && !studio.isMobile }"
            :placeholder="tr('输入指令或提问…')"
            @input="onTextareaLiveInput"
            @compositionstart="onCompositionStart"
            @compositionupdate="onTextareaLiveInput"
            @compositionend="onCompositionEnd"
            @keydown="onKeydown"
            @keyup="syncMentionCursor"
            @click="syncMentionCursor"
            @select="syncMentionCursor"
            @paste="onPaste"
          />

          <div class="composer-foot" :class="{ 'mobile-foot': studio.isMobile }">
            <div
              v-memo="[
                activeThread?.id, hasDraftText, composerImpulse, stashing, drawerOpen,
                locale,
                studio.isMobile,
                openMenu,
                uploading,
                isGroupThread,
                currentAgent,
                currentModelLabel,
                currentEffortLabel,
                currentEffortValue,
                modelUpdatedPulse,
                studio.probingAgent,
              ]"
              class="foot-left"
            >
              <button v-if="hasDraftText" type="button" class="icon-btn stash-chat" :disabled="stashing"
                :title="shortcutTitle('composer.stash', tr('存入随记'))" :aria-label="shortcutTitle('composer.stash', tr('存入随记'))" @click="stashDraftToScratch">
                <BookmarkPlus :size="15" /><span>{{ tr('存入随记') }}</span>
              </button>
              <QuickTools v-if="!studio.isMobile" :drawer-open="drawerOpen" :thread="activeThread" @mention="insertMention"
                @draft="toggleDrawer()" @open="openMenu = null" />
              <!-- Mobile: Single '+' tools button + quiet unified AgentIcon+Model trigger -->
              <template v-if="studio.isMobile">
                <button
                  ref="mobilePlusTrigger"
                  type="button"
                  class="icon-btn mobile-plus-btn"
                  :class="{ open: openMenu === 'mobile-tools' }"
                  :title="tr('更多工具与会话操作')"
                  :aria-label="tr('更多工具与会话操作')"
                  aria-haspopup="dialog"
                  :aria-expanded="openMenu === 'mobile-tools'"
                  @click="toggleMenu('mobile-tools')"
                >
                  <Loader2 v-if="uploading" :size="15" class="spin" />
                  <Plus v-else :size="16" class="plus-ic" />
                </button>
                <input
                  ref="uploadInputEl"
                  type="file"
                  multiple
                  class="sr-upload-input"
                  @change="onUploadInputChange"
                />

                <div v-if="!isGroupThread && currentAgent" class="menu-anchor mobile-model-anchor">
                  <button
                    ref="modelTriggerEl"
                    type="button"
                    class="quiet-trigger muted-trigger mobile-model-trigger"
                    :class="{ open: openMenu === 'model', 'just-updated': modelUpdatedPulse }"
                :title="shortcutTitle('composer.model', tr('切换模型与思考强度（{0}{1}）', [currentModelLabel, currentEffortLabel ? ' · ' + currentEffortLabel : '']))"
                    @click="toggleMenu('model')"
                  >
                    <AgentIcon :backend="currentAgent.backend || currentAgent.id" :name="currentAgent.name" :size="13" />
                    <span class="trigger-label model-label mobile-model-label">
                      <span class="model-name-txt">{{ currentModelLabel }}</span>
                      <template v-if="currentEffortLabel">
                        <span class="model-effort-dot">·</span>
                        <span class="model-effort-tag" :style="{ color: effortColorFor(currentEffortValue) }">{{ currentEffortLabel }}</span>
                      </template>
                    </span>
                    <Loader2 v-if="studio.probingAgent" :size="11" class="spin probe-ic" />
                    <ChevronDown v-else :size="11" class="trigger-chev" />
                  </button>
                </div>
              </template>

              <!-- Desktop: Full Agent + Model & Thinking Effort triggers -->
              <template v-else>
                <div v-if="!isGroupThread && currentAgent" class="menu-anchor">
                  <button
                    type="button"
                    class="quiet-trigger agent-trigger"
                    :class="{ open: openMenu === 'agent' }"
                    :title="shortcutTitle('composer.agent', tr('切换 Coding Agent'))"
                    @click="toggleMenu('agent')"
                  >
                    <AgentIcon :backend="currentAgent.backend || currentAgent.id" :name="currentAgent.name" :size="15" />
                    <span class="trigger-label">{{ currentAgent.name }}</span>
                    <ChevronDown :size="12" class="trigger-chev" />
                  </button>
                </div>

                <div v-if="!isGroupThread && currentAgent" class="menu-anchor">
                  <button
                    ref="modelTriggerEl"
                    type="button"
                    class="quiet-trigger muted-trigger model-trigger"
                    :class="{ open: openMenu === 'model', 'just-updated': modelUpdatedPulse }"
                    :title="shortcutTitle('composer.model', tr('切换模型与思考强度（{0}{1}）', [currentModelLabel, currentEffortLabel ? ' · ' + currentEffortLabel : '']))"
                    @click="toggleMenu('model')"
                  >
                    <span class="trigger-label model-label">
                      <span class="model-name-txt">{{ currentModelLabel }}</span>
                      <template v-if="currentEffortLabel">
                        <span class="model-effort-dot">·</span>
                        <span class="model-effort-tag" :style="{ color: effortColorFor(currentEffortValue) }">{{ currentEffortLabel }}</span>
                      </template>
                    </span>
                    <Loader2 v-if="studio.probingAgent" :size="11" class="spin probe-ic" />
                    <ChevronDown v-else :size="12" class="trigger-chev" />
                  </button>
                </div>
              </template>
            </div>

            <div
              v-memo="[
                locale,
                studio.isMobile,
                isGroupThread,
                currentAgent,
                currentModelValue,
                uploading,
                openMenu,
                hasDraftText,
                composerImpulse,
                activeThread?.running,
                drawerOpen,
                hasPayload,
                sending,
                switchingAgent,
              ]"
              class="foot-right"
            >
              <AccountQuotaStatus v-if="currentAgent" :backend="currentAgent.backend" :agent-id="currentAgent.id"
                :agent-name="currentAgent.name" :model="currentModelValue" :active="openMenu === 'quota'"
                @toggle="toggleMenu('quota')" />
              <button v-if="!studio.isMobile" ref="usageTrigger" type="button" class="icon-btn opt-trigger usage-trigger"
                :class="{ active: openMenu === 'usage' }" :title="tr('会话用量与设置')"
                :aria-label="tr('会话用量与设置')" aria-haspopup="dialog" :aria-expanded="openMenu === 'usage'"
                @click="toggleMenu('usage')">
                <Ellipsis :size="18" />
              </button>
              <template v-if="!studio.isMobile">
                <input
                  ref="uploadInputEl"
                  type="file"
                  multiple
                  class="sr-upload-input"
                  @change="onUploadInputChange"
                />

              </template>

              <button
                v-if="activeThread?.running"
                type="button"
                class="stop-btn"
                :title="tr('停止当前执行')"
                @click="cancelTurn"
              >
                <Square :size="11" fill="currentColor" />
              </button>

              <button
                v-if="!activeThread?.running || hasPayload || composerImpulse !== 'idle'"
                type="button"
                class="send-btn"
                :class="{
                  ready: hasPayload || composerImpulse !== 'idle',
                  launching: composerImpulse !== 'idle',
                  'impulse-sent': composerImpulse === 'sent',
                  'impulse-queued': composerImpulse === 'queued',
                }"
                :disabled="(!hasPayload && composerImpulse === 'idle') || sending || uploading || switchingAgent"
                :title="shortcutTitle('composer.send', activeThread?.running ? tr('加入执行队列') : tr('发送'))"
                @click="submit(false)"
              >
                <span class="send-icon-clip">
                  <Check v-if="composerImpulse === 'sent'" :size="15" :stroke-width="2.6" class="send-check-pop" />
                  <ArrowUp v-else :size="15" :stroke-width="2.2" class="send-arrow" />
                </span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.directory-confirm { overflow-wrap: anywhere; font-size: 14px; }
.directory-confirm bdi { display: block; white-space: pre-wrap; max-height: 6em; overflow: auto; }
.directory-confirm button { min-height: 44px; }
.quotes { max-height: 18dvh; overflow: auto; }
.quote-chip { display:flex; align-items:center; background:var(--accent-soft); border-radius:10px; margin-bottom:4px; }
.quote-chip button { padding:8px; color:var(--ink-secondary); }
.quote-chip button:first-child { flex:1; text-align:left; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }

.stash-chat {
  width: auto; min-width: var(--ui-control-h-sm); padding: 0 7px; gap: 4px; flex-shrink: 0;
  font-size: var(--ui-font-sub); color: var(--accent-color); border-radius: var(--radius-pill);
}
@media (max-width: 420px) { .stash-chat svg { display: none; } }
.composer-agent-login { margin-bottom: 6px; padding: 6px 10px; }
.composer-shell {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  width: 100%;
  pointer-events: none;
}

.composer-glass-veil {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(44px + var(--safe-bottom));
  z-index: 14;
  pointer-events: none;
  overflow: hidden;
}
.composer-glass-veil .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
  background: var(--glass-edge-bottom-tint);
  -webkit-mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
  mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
}

.composer-inner {
  position: relative;
  z-index: 16;
  width: 100%;
  max-width: calc(var(--chat-content-max-width, 900px) + 44px);
  margin: 0 auto;
  padding: 4px 22px 16px;
  pointer-events: none;
  transition: max-width 220ms var(--ease-out);
}
.composer-inner > * {
  pointer-events: auto;
}

.composer-card-wrap {
  position: relative;
}

.composer-card {
  position: relative;
  align-content: end;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-composer-rim-top) var(--glass-composer-rim-side) var(--glass-composer-rim-bottom);
  border-radius: 20px;
  background: var(--glass-composer-bg);
  background-clip: padding-box;
  box-shadow: var(--glass-composer-shadow);
  backdrop-filter: var(--glass-composer-blur);
  -webkit-backdrop-filter: var(--glass-composer-blur);
  padding: 12px 14px 10px 16px;
  transition:
    border-color 180ms var(--ease-out),
    box-shadow 220ms var(--ease-tactile),
    transform 220ms var(--ease-tactile);
}
.composer-card.dragging-files {
  outline: 2px dashed var(--accent-color);
  outline-offset: -3px;
}
.composer-card:focus-within {
  transform: translateY(-1px);
  border-color: color-mix(in srgb, var(--accent-color) 46%, var(--glass-composer-rim-side));
  border-top-color: var(--glass-rim-border-top);
  box-shadow: var(--glass-composer-shadow-focus);
}

.composer-impulse-sweep {
  position: absolute;
  inset: 0;
  border-radius: inherit;
  overflow: hidden;
  pointer-events: none;
  z-index: 3;
}
.composer-impulse-sweep::after {
  content: '';
  position: absolute;
  top: -20%;
  bottom: -20%;
  left: 0;
  width: 45%;
  transform: translate3d(-110%, 0, 0) skewX(-22deg);
  background: linear-gradient(
    90deg,
    transparent 0%,
    color-mix(in srgb, var(--accent-color) 26%, rgba(255, 255, 255, 0.42)) 50%,
    transparent 100%
  );
  animation: composerSheenSweep 440ms var(--ease-tactile) forwards;
}
.composer-impulse-sweep.sent::after {
  background: linear-gradient(
    90deg,
    transparent 0%,
    color-mix(in srgb, var(--success) 24%, rgba(255, 255, 255, 0.46)) 50%,
    transparent 100%
  );
}
@keyframes composerSheenSweep {
  0% {
    transform: translate3d(-110%, 0, 0) skewX(-22deg);
    opacity: 0.95;
  }
  100% {
    transform: translate3d(280%, 0, 0) skewX(-22deg);
    opacity: 0;
  }
}
.composer-card::after {
  content: '';
  position: absolute;
  inset: -1px;
  border-radius: inherit;
  pointer-events: none;
  opacity: 0;
  border: 1px solid transparent;
}
.composer-card.impulse-sent {
  animation: composerSendRecoil 420ms var(--ease-recoil);
}
.composer-card.impulse-sent::after {
  border-color: color-mix(in srgb, var(--success) 68%, var(--glass-composer-rim-side));
  box-shadow: 0 0 0 4px color-mix(in srgb, var(--success) 24%, transparent);
  animation: composerImpulseRing 420ms var(--ease-recoil);
}
.composer-card.impulse-queued {
  animation: composerQueueRecoil 380ms var(--ease-recoil);
}
.composer-card.impulse-queued::after {
  border-color: color-mix(in srgb, var(--accent-color) 66%, var(--glass-composer-rim-side));
  box-shadow: 0 0 0 4px color-mix(in srgb, var(--accent-color) 22%, transparent);
  animation: composerImpulseRing 380ms var(--ease-recoil);
}
@keyframes composerSendRecoil {
  0% { transform: translateY(-1px) scale(1); }
  26% { transform: translateY(2px) scale(0.978); }
  62% { transform: translateY(-1.5px) scale(1.006); }
  100% { transform: translateY(-1px) scale(1); }
}
@keyframes composerQueueRecoil {
  0% { transform: translateY(-1px) scale(1); }
  28% { transform: translateY(1.5px) scale(0.982); }
  100% { transform: translateY(-1px) scale(1); }
}
@keyframes composerImpulseRing {
  0% { opacity: 0; }
  28% { opacity: 1; }
  100% { opacity: 0; }
}

.slash-input-hint {
  color: var(--ink-secondary);
  font-size: var(--ui-font-sub);
  padding: 4px 12px;
  overflow-wrap: anywhere;
}
.composer-input {
  width: 100%;
  min-height: var(--ui-control-h-sm);
  max-height: 210px;
  border: none;
  outline: none;
  background: transparent;
  resize: none;
  font-family: var(--font-sans);
  font-size: calc(15.5px * var(--ui-prose-scale));
  line-height: 1.58;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: none;
}
.composer-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.composer-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 6px;
  padding-top: 2px;
  border-top: none;
}
.foot-left {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.foot-right {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

@media (min-width: 769px) {
  .composer-inner {
    container: composer / inline-size;
  }

  /* The footer shares the empty input row. Its right edge never leaves the bottom. */
  .composer-input {
    display: block;
  }
  .composer-input::placeholder {
    color: var(--vibrancy-text-secondary, var(--ink-secondary));
    opacity: 1;
  }
  .composer-foot {
    margin-top: 8px;
    padding-top: 0;
    pointer-events: none;
  }
  .foot-left,
  .foot-right {
    pointer-events: auto;
  }

  /* QuickTools can transfer focus to its teleported menu. */
  .composer-card.can-compact:not(:focus-within):not(:has([aria-expanded="true"])) {
    --composer-motion: 180ms cubic-bezier(.38, 0, .18, 1);
    --tools-motion: 75ms ease-in;
    --tools-visibility-delay: 75ms;
    --rim-duration: 0s;
    --rim-start: -55%;
    border-radius: 25px;
    padding-top: 10px;

    .composer-input {
      min-height: var(--ui-control-h-sm);
      width: calc(100% - (var(--ui-control-h-sm) * 2 + 20px));
    }
    .composer-foot {
      margin-top: calc(-1 * var(--ui-control-h-sm));
    }
    .foot-left {
      visibility: hidden;
      pointer-events: none;
      opacity: 0;
      transform: translateY(7px);
    }
  }
}

@media (min-width: 769px) and (prefers-reduced-motion: no-preference) {
  .composer-card {
    --composer-motion: 380ms cubic-bezier(.2, 1.5, .36, 1);
    --tools-motion: 260ms var(--ease-tactile) 55ms;
    transition:
      padding-top var(--composer-motion),
      border-radius var(--composer-motion),
      border-color 180ms var(--ease-out),
      box-shadow 220ms var(--ease-tactile),
      transform 220ms var(--ease-tactile);
  }

  /* Use the existing masked glass rim. Leave the optical backdrop and text unscaled. */
  .composer-card::before {
    background: var(--glass-refract-sweep) var(--rim-start, 155%) 0 / 34% 100% no-repeat, var(--kyant-rim-default);
    transition: background-position var(--rim-duration, 490ms) cubic-bezier(.24, .64, .36, 1);
  }
  .composer-input.has-room {
    transition: min-height var(--composer-motion);
  }
  .composer-foot {
    transition: margin-top var(--composer-motion);
  }
  .foot-left {
    transition:
      opacity var(--tools-motion),
      transform var(--tools-motion),
      visibility 0s linear var(--tools-visibility-delay, 0s);
  }
  .foot-left:focus-within {
    transition: none;
  }
}

.menu-anchor {
  position: relative;
}
.quiet-trigger {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: var(--ui-control-h-sm);
  padding: 0 10px;
  border-radius: var(--radius-sm);
  background: transparent;
  background-clip: padding-box;
  border: 1px solid transparent;
  box-shadow: none;
  font-size: var(--ui-font-control);
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  transition:
    background 140ms var(--ease-out),
    border-color 140ms var(--ease-out),
    box-shadow 180ms var(--ease-liquid),
    color 140ms var(--ease-out),
    filter 150ms var(--ease-out);
}
.quiet-trigger:active {
  filter: brightness(1.07);
  transition-duration: 85ms;
}
.quiet-trigger:hover,
.quiet-trigger.open {
  background: color-mix(in srgb, var(--glass-tint) 36%, transparent);
  border-color: color-mix(in srgb, var(--glass-border) 68%, transparent);
  color: var(--accent-color);
}
.model-trigger.just-updated {
  animation: softConfirmPulse 500ms var(--ease-tactile);
}
@keyframes softConfirmPulse {
  0% {
    background: color-mix(in srgb, var(--accent-color) 18%, transparent);
    color: var(--accent-color);
  }
  100% {
    background: transparent;
  }
}
.muted-trigger {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-weight: 450;
}
.muted-trigger:hover,
.muted-trigger.open {
  color: var(--accent-color);
}
.trigger-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: calc(164px * var(--ui-scale));
}
.model-label {
  display: inline-flex;
  align-items: center;
  max-width: calc(272px * var(--ui-scale));
  min-width: 0;
}
.model-name-txt {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.model-effort-dot {
  margin: 0 3px;
  opacity: 0.55;
  flex-shrink: 0;
}
.model-effort-tag {
  color: var(--accent-color);
  font-weight: 600;
  flex-shrink: 0;
  white-space: nowrap;
}
.trigger-chev {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
  transition: transform 200ms var(--ease-liquid);
}
.quiet-trigger.open .trigger-chev {
  transform: rotate(180deg);
}
.probe-ic {
  color: var(--accent-color);
  margin-left: 2px;
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}

.opt-trigger {
  position: relative;
  height: var(--ui-control-h-sm);
  width: var(--ui-control-h-sm);
  border-radius: var(--radius-pill);
  background: transparent;
  border: 1px solid transparent;
  box-shadow: none;
}
.opt-trigger:hover,
.opt-trigger.active {
  background: color-mix(in srgb, var(--glass-tint) 36%, transparent);
  border-color: color-mix(in srgb, var(--glass-border) 68%, transparent);
  box-shadow: none;
  color: var(--accent-color);
}

.stop-btn {
  position: relative;
  width: var(--ui-control-h-sm);
  height: var(--ui-control-h-sm);
  border-radius: var(--radius-pill);
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 32%, transparent);
  color: var(--danger);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), transform 120ms var(--ease-out);
}
.stop-btn:hover {
  background: var(--danger);
  color: #ffffff;
}
.stop-btn:active {
  transform: scale(0.95);
}
.stop-btn::before,
.send-btn::before {
  content: '';
  position: absolute;
  inset: -4px -2px;
  border-radius: inherit;
}
.send-btn:disabled::before {
  pointer-events: none;
}

.send-btn {
  width: var(--ui-control-h-sm);
  height: var(--ui-control-h-sm);
  margin-left: 2px;
  border-radius: var(--radius-pill);
  background: color-mix(in srgb, var(--ink-muted) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  box-shadow: none;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  display: inline-flex;
  align-items: center;
  justify-content: center;
  position: relative;
  overflow: visible;
  transition:
    background 150ms var(--ease-out),
    border-color 150ms var(--ease-out),
    box-shadow 150ms var(--ease-out),
    color 150ms var(--ease-out),
    transform 190ms var(--ease-recoil);
}
.send-icon-clip {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  border-radius: inherit;
  overflow: hidden;
}
.send-btn.ready {
  background: linear-gradient(
    180deg,
    color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%,
    var(--accent-solid) 100%
  );
  border-color: var(--accent-solid-border);
  color: #ffffff;
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 2px 8px -2px color-mix(in srgb, var(--accent-solid) 50%, transparent);
}
.send-btn.impulse-sent {
  background: linear-gradient(
    180deg,
    color-mix(in srgb, var(--success-solid) 88%, #ffffff) 0%,
    var(--success-solid) 100%
  );
  border-color: color-mix(in srgb, var(--success-solid) 74%, #000000);
  color: #ffffff;
  opacity: 1 !important;
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 3px 12px -2px color-mix(in srgb, var(--success-solid) 52%, transparent);
}
.send-btn.impulse-queued {
  opacity: 1 !important;
}
.send-btn.launching::after {
  content: '';
  position: absolute;
  inset: -2px;
  border-radius: 50%;
  border: 2px solid var(--accent-color);
  pointer-events: none;
  animation: sendRingBurst 460ms var(--ease-tactile) forwards;
}
.send-btn.impulse-sent::after {
  border-color: var(--success);
}
@keyframes sendRingBurst {
  0% { transform: scale(0.95); opacity: 0.78; }
  100% { transform: scale(1.85); opacity: 0; }
}
.send-btn.ready:hover:not(:disabled) {
  transform: translateY(-0.5px) scale(1.04);
  filter: brightness(1.06);
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 4px 12px -2px color-mix(in srgb, var(--accent-solid) 58%, transparent);
}
.send-btn:active:not(:disabled),
.send-btn[data-pressed='true']:not(:disabled) {
  transform: translateY(0.5px) scale(0.88);
  box-shadow: 0 1px 3px color-mix(in srgb, var(--accent-color) 40%, transparent);
  transition-duration: 60ms;
}
.send-check-pop {
  animation: sendCheckPop 320ms var(--ease-recoil);
}
@keyframes sendCheckPop {
  0% { transform: scale(0.35) rotate(-18deg); opacity: 0; }
  60% { transform: scale(1.18) rotate(4deg); opacity: 1; }
  100% { transform: scale(1) rotate(0deg); opacity: 1; }
}
.send-btn.launching .send-arrow {
  animation: arrowLaunch 340ms var(--ease-recoil);
}
@keyframes arrowLaunch {
  0% { transform: translateY(0); opacity: 1; }
  40% { transform: translateY(-9px) scale(0.9); opacity: 0; }
  45% { transform: translateY(9px) scale(0.9); opacity: 0; }
  100% { transform: translateY(0) scale(1); opacity: 1; }
}

.sr-upload-input {
  display: none;
}
.attach-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 6px;
}
.attach-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-height: calc(28px * var(--ui-scale));
  padding: 3px 9px 3px 10px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-sub);
  background: var(--glass-inline-chip-sheen), var(--glass-inline-code-bg);
  border: 1px solid var(--glass-inline-code-border);
  border-top-color: var(--glass-inline-chip-rim-top);
  border-bottom-color: var(--glass-inline-chip-rim-bottom);
  box-shadow: var(--glass-inline-chip-shadow);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  animation: chipPop 220ms var(--ease-spring);
}
@keyframes chipPop {
  from { opacity: 0; transform: scale(0.88) translateY(3px); }
  to { opacity: 1; transform: scale(1) translateY(0); }
}
.attach-ic {
  color: var(--link-color);
  flex-shrink: 0;
}
.attach-name {
  max-width: 190px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 500;
}
.attach-size {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
}
.attach-rm {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22px * var(--ui-scale));
  height: calc(22px * var(--ui-scale));
  border-radius: 50%;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.attach-rm:hover {
  background: var(--danger-soft);
  color: var(--danger);
}

/* The dialogue can be much narrower than the window beside a canvas. */
@container composer (max-width: 580px) {
  .foot-left .menu-anchor:has(.model-trigger) {
    min-width: 0;
  }
  .model-trigger {
    max-width: 100%;
  }
  .agent-trigger .trigger-label,
  .model-effort-dot,
  .model-effort-tag,
  .foot-left :deep(.compact-tools button > span:not(.small-count)) {
    display: none;
  }
}
@container composer (max-width: 320px) {
  .composer-card {
    padding-inline: 10px 8px;
  }
  .foot-left .quiet-trigger {
    padding-inline: 4px;
    gap: 2px;
  }
  .agent-trigger .trigger-chev,
  .foot-left :deep(.compact-tools .small-count) {
    display: none;
  }
}

@media (max-width: 768px) {
  .composer-glass-veil {
    height: calc(28px + var(--safe-bottom));
  }
  .composer-inner {
    padding: 2px max(10px, var(--safe-right)) max(8px, var(--safe-bottom)) max(10px, var(--safe-left));
  }
  .composer-card {
    border-radius: 22px;
    padding: 10px 9px 8px 9px;
  }
  .composer-input {
    font-size: max(16px, calc(16px * var(--ui-prose-scale)));
    line-height: 1.45;
    max-height: 140px;
    padding: 0 5px;
  }
  .attach-bar {
    padding-inline: 4px;
  }
  .composer-foot.mobile-foot {
    gap: 6px;
    margin-top: 5px;
    padding-top: 0;
    border-top: none;
  }
  .foot-left {
    flex: 1;
    min-width: 0;
    gap: 5px;
  }
  .foot-right {
    gap: 6px;
  }
  .mobile-plus-btn {
    width: var(--ui-control-h-sm);
    height: var(--ui-control-h-sm);
    border-radius: 50%;
    flex-shrink: 0;
    color: var(--vibrancy-text-secondary, var(--ink-secondary));
    background: color-mix(in srgb, var(--glass-tint) 30%, transparent);
    transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
  }
  .mobile-plus-btn .plus-ic {
    transition: transform 200ms var(--ease-liquid);
  }
  .mobile-plus-btn.open {
    color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  }
  .mobile-plus-btn.open .plus-ic {
    transform: rotate(45deg);
  }
  .mobile-model-anchor {
    flex: 0 1 auto;
    min-width: 0;
    max-width: 100%;
  }
  .mobile-model-trigger {
    height: var(--ui-control-h-sm);
    max-width: 100%;
    padding: 0 8px;
    gap: 6px;
    background: transparent !important;
    border-color: transparent !important;
    box-shadow: none !important;
    color: var(--vibrancy-text-primary, var(--ink-primary));
  }
  .mobile-model-label {
    max-width: 100%;
    font-size: var(--ui-font-control);
  }
  .menu-anchor {
    position: static;
    min-width: 0;
  }
  .opt-trigger,
  .stop-btn,
  .send-btn {
    width: var(--ui-control-h-sm);
    height: var(--ui-control-h-sm);
  }
}

@media (max-width: 680px) {
  .quiet-trigger {
    height: var(--ui-control-h-sm);
    padding: 0 8px;
    gap: 5px;
    max-width: 100%;
  }
}

@media (max-width: 480px) {
  .agent-trigger {
    padding: 0 8px;
    flex-shrink: 0;
  }
  .agent-trigger .trigger-label {
    display: none;
  }
  .model-label:not(.mobile-model-label) {
    max-width: 156px;
  }
}

@media (hover: none) {
  .quiet-trigger:hover,
  .quiet-trigger.open {
    transform: none;
  }
}
</style>
