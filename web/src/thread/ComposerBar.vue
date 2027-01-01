<script setup lang="ts">
import { useUiStore, type ComposerDraft } from '@/stores/uiStore'
import { isPreviewableImagePath, type UploadedFile } from '@/kernel/upload'
import { fileRawUrl } from '@/utils/fileRenderers'
import QuickTools from './QuickTools.vue'
import DraftComposer from './DraftComposer.vue'
import ComposerMentionPalette from './ComposerMentionPalette.vue'
import { useI18n } from '@/i18n'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowUp, AtSign, BookmarkPlus, Check, ChevronDown, Ellipsis, FileText, Loader2, Paperclip, Plus, Square, Users, X } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import UploadProgressBar from '@/components/UploadProgressBar.vue'
import { dispatchCommand } from '@/kernel/protocol'
import type { ScratchView } from '@/kernel/types'
import { useBtwStore } from '@/stores/btwStore'
import { scratchText, useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { registerDirtyGuard } from '@/utils/assetRecovery'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { vibrateTap } from '@/utils/touchHaptics'
import { isCoarsePointer, useAutoResizeTextarea } from '@/utils/useAutoResizeTextarea'
import { effortColorFor } from './composerEffort'
import AccountQuotaStatus from '@/components/AccountQuotaStatus.vue'
import { useComposerAgent } from './useComposerAgent'
import { useComposerMenu } from './useComposerMenu'
import { useComposerQueue } from './useComposerQueue'
import { useComposerPulse } from './useComposerPulse'
import { isSlashCommand, useComposerTriggers } from './useComposerTriggers'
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
const btw = useBtwStore()
const draft = ref('')
const drawerOpen = ref(false)
const stashing = ref(false)
const cardEl = ref<HTMLElement | null>(null)
const inserted = new Map<string, ScratchView>()
const sending = ref(false)
const textareaEl = ref<HTMLTextAreaElement | null>(null)

const { scheduleResize, resetHeight } = useAutoResizeTextarea(textareaEl, 210)

const activeThread = computed(() => studio.activeThread)
const isSharedThread = computed(() => studio.isActiveThreadShared)
const isCollaborator = computed(() => Boolean(studio.activeOwnerUserId))
const sharedHint = computed(() => {
  if (!isCollaborator.value) return tr('共享中 · 直接发送可触发 AI')
  if (studio.activeWorkspace?.threadOnlyShare) return tr('仅共享对话，AI 无法访问原目录 · @代理 触发 AI')
  if (studio.activeWorkspace?.sharePermission === 'view') return tr('目录只读 · @代理 触发 AI')
  return tr('共享中 · @代理 触发 AI')
})
const canEditThreadAgent = computed(() => studio.isOwnThread(activeThread.value))
const {
  shellEl, composerWrapEl, modelTriggerEl, modelMenuStyle, usageTrigger, mobilePlusTrigger,
  openMenu, toggleMenu, closeAgentMenu, scheduleMenuClose,
} = useComposerMenu(restoreChatFocus)
const {
  currentAgent, isGroupThread, switchingAgent, modelOption, fastMode, effortChoices,
  defaultModelValue, defaultEffortValue, savingDefault, currentModelValue, currentModelLabel,
  currentEffortValue, currentEffortLabel,
  modelUpdatedPulse, refreshPulse, toggleFastMode, selectAgent, selectModel, selectThinkingEffort,
  toggleDefaultModel, toggleDefaultEffort, refreshModelOptions,
} = useComposerAgent(closeAgentMenu, scheduleMenuClose)

watch(openMenu, (menu) => {
  if (menu === 'model' && currentAgent.value) void studio.loadAgentMeta(currentAgent.value.id)
})

const {
  queueItems, queueExpanded, queueCatchPulse, zapPulseId, triggerQueueCatch, pendingDirectory,
  confirmDirectory, reviseQueue, clearQueue, prioritizeQueueItem, removeQueueItem,
} = useComposerQueue(restoreQueuedDraft)
const { value: composerImpulse, trigger: pulseComposer } =
  useComposerPulse<'idle' | 'sent' | 'queued'>('idle', 540)

let unregisterOverlayCloser: (() => void) | null = null
let unregisterShortcuts: (() => void)[] = []

const canUpload = computed(() => Boolean(studio.activeWorkspace) && !studio.isActiveCanvasReadOnly)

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
  getOwnerUserId: () => studio.activeWorkspaceOwnerUserId,
  canUpload: () => canUpload.value,
  onError: (msg) => studio.setError(msg),
  beforeOpenPicker: () => {
    openMenu.value = null
  },
})

const draggingFiles = ref(false)
const brokenComposerThumbs = ref<Set<string>>(new Set())

watch(
  () => [studio.activeWorkspace?.id, studio.activeWorkspaceOwnerUserId, uploadedFiles.value.length],
  ([wsId, ownerId, count], [prevWsId, prevOwnerId]) => {
    if (brokenComposerThumbs.value.size && (wsId !== prevWsId || ownerId !== prevOwnerId || count === 0)) {
      brokenComposerThumbs.value = new Set()
    }
  },
)

function markComposerThumbBroken(path: string) {
  if (brokenComposerThumbs.value.has(path)) return
  const next = new Set(brokenComposerThumbs.value)
  next.add(path)
  brokenComposerThumbs.value = next
}

function composerThumbUrl(path: string): string {
  if (!isPreviewableImagePath(path) || brokenComposerThumbs.value.has(path)) return ''
  const wsId = studio.activeWorkspace?.id
  if (!wsId) return ''
  return fileRawUrl(wsId, path, studio.activeWorkspaceOwnerUserId)
}

const hasImageAttachment = computed(() => uploadedFiles.value.some((f) => Boolean(composerThumbUrl(f.path))))

function onFileDrag(e: DragEvent) {
  const transfer = e.dataTransfer
  if (!transfer || !(transfer.types.includes('Files') || transfer.files.length)) return
  e.preventDefault()
  const accept = !uploading.value && canUpload.value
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

// The right-hand controls (including Stop) stay available even during a run.
const canCompact = computed(() =>
  !drawerOpen.value && !studio.isMobile && !isSharedThread.value && !quotes.value.length && !draft.value && !uploadedFiles.value.length && !uploading.value &&
  !sending.value && !switchingAgent.value && !openMenu.value && !queueItems.value.length &&
  composerImpulse.value === 'idle',
)

const quotes = ref<{ text: string; source: string }[]>([])

const {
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
} = useComposerTriggers({
  draft,
  textareaEl,
  drawerOpen,
  activeThread,
  currentAgent,
  hasAttachments: computed(() => quotes.value.length > 0 || uploadedFiles.value.length > 0),
  scheduleResize,
  closeOpenMenu: () => {
    openMenu.value = null
  },
})

watch(
  [() => studio.isMobile, () => studio.activeThreadId, () => currentAgent.value?.id],
  () => {
    openMenu.value = null
  },
)

const ui = useUiStore()
type Quote = { text: string; source: string }
const pending = ui.composerDrafts
let disposed = false
const composerKey = computed(() => studio.activeThreadId || 'new:' + studio.activeWorkspaceKey)
function remember(key: string, value: ComposerDraft) {
  if (value.text || value.files.length || value.quotes.length) {
    pending.set(key, value)
    ui.pendingThreads.add(key)
  } else {
    pending.delete(key)
    ui.pendingThreads.delete(key)
  }
}
function stashCurrent(key: string) {
  remember(key, { text: draft.value, files: uploadedFiles.value, quotes: quotes.value,
    caret: textareaEl.value?.selectionStart ?? draft.value.length, sources: [...inserted.values()] })
}
function restoreCurrent(key: string) {
  const input = textareaEl.value
  const saved = pending.get(key)
  pending.delete(key)
  ui.pendingThreads.delete(key)
  drawerOpen.value = queueExpanded.value = false
  resetImeState()
  resetUpload()
  inserted.clear()
  applyTextareaSnapshot(input, saved?.text || '', saved?.caret ?? 0)
  quotes.value = saved?.quotes || []
  uploadedFiles.value = saved?.files || []
  for (const sc of saved?.sources || []) inserted.set(sc.id, sc)
  void nextTick(() => {
    if (key === composerKey.value && saved) input?.setSelectionRange(saved.caret, saved.caret)
  })
}
if (pending.has(composerKey.value)) restoreCurrent(composerKey.value)
watch([composerKey, () => studio.sessionEpoch], ([key, epoch], [old, prior]) => {
  if (epoch !== prior) {
    pending.clear()
    ui.pendingThreads.clear()
  } else stashCurrent(old)
  restoreCurrent(key)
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
  if (!inserted.size) return
  for (const [id, sc] of inserted) {
    if (!value.includes(scratchText(sc))) inserted.delete(id)
  }
}, { flush: 'sync' })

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

onMounted(() => {
  const input = textareaEl.value
  unregisterShortcuts = [
    registerCommand('composer.send', () => submit(false), input),
    registerCommand('composer.stash', () => stashDraftToScratch(), input),
    registerCommand('composer.agent', () => { if (!isGroupThread.value && canEditThreadAgent.value) toggleMenu('agent') }),
    registerCommand('composer.model', () => { if (!isGroupThread.value && canEditThreadAgent.value) toggleMenu('model') }),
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

const unregisterComposerDirtyGuard = registerDirtyGuard(() =>
  Boolean(draft.value.trim() || uploadedFiles.value.length || uploading.value || sending.value),
)

onBeforeUnmount(() => {
  disposed = true
  stashCurrent(composerKey.value)
  unregisterComposerDirtyGuard()
  unregisterShortcuts.forEach(unregister => unregister())
  unregisterShortcuts = []
  unregisterOverlayCloser?.()
  unregisterOverlayCloser = null
  cancelUpload()
})

const hasDraftText = computed(() => (liveInputText.value || draft.value).trim().length > 0)
const hasPayload = computed(() => hasDraftText.value || uploadedFiles.value.length > 0 || quotes.value.length > 0)

async function submit(interrupt = false) {
  drawerOpen.value = false
  const el = textareaEl.value
  const liveRaw = el ? el.value : liveInputText.value
  const hadUncommittedIme = getIsImeComposing() || Boolean(el && el.value !== draft.value)
  const originalDraft = liveRaw || draft.value
  let key = composerKey.value
  const included = quotes.value
  if (btwCommand.value !== undefined && draft.value === originalDraft) {
    const btwQuestion = [included.map((q) => q.text).join('').trim(), btwCommand.value].filter(Boolean).join('\n\n')
    if (hadUncommittedIme) {
      armImeLock(el, '', 0, 400)
    } else {
      resetImeState()
    }
    applyTextareaSnapshot(el, '', 0)
    quotes.value = []
    resetHeight()
    btw.open(btwQuestion)
    return
  }
  if (agendaCommand.value !== undefined && draft.value === originalDraft) {
    if (!agendaCommand.value || hadUncommittedIme) return
    // A slash command previews a personal item locally, including in shared chats.
    stage.openSchedule({
      text: agendaCommand.value,
      source: { kind: 'agenda', ref: 'slash' },
    }, studio.isMobile)
    applyTextareaSnapshot(el, '', 0)
    resetHeight()
    return
  }
  const text = (included.map(q => q.text).join('') + originalDraft).trim()
  const workspace = studio.activeWorkspace?.id
  const epoch = studio.sessionEpoch
  const files = uploadedFiles.value.slice()
  if ((!text && files.length === 0) || sending.value || uploading.value || switchingAgent.value) return
  const wasRunning = Boolean(activeThread.value?.running)
  sending.value = true
  if (hadUncommittedIme) {
    armImeLock(el, '', 0, 400)
  } else {
    resetImeState()
  }
  const used = [...inserted.values()].filter(sc => originalDraft.includes(scratchText(sc)))
  applyTextareaSnapshot(el, '', 0)
  uploadedFiles.value = []
  quotes.value = []
  resetHeight()
  vibrateTap(wasRunning ? 8 : 12)
  pulseComposer(wasRunning ? 'queued' : 'sent')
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
    if (studio.activeThreadId) await studio.sendMessage(finalMessage, interrupt)
    else await studio.sendMessage(finalMessage, interrupt, undefined, undefined, id => { key = id })
    if (epoch === studio.sessionEpoch && used.length) void scratch.markUsed(used)
  } catch {
    if (epoch !== studio.sessionEpoch) return
    if (disposed || composerKey.value !== key) {
      const current = pending.get(key)
      remember(key, { text: [originalDraft, current?.text].filter(Boolean).join('\n'), caret: originalDraft.length,
        files: [...files, ...current?.files || []], quotes: [...included, ...current?.quotes || []],
        sources: [...used, ...current?.sources || []] })
      return
    }
    quotes.value = [...included, ...quotes.value]
    clearImeLock()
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
        if (
          e.key === 'Enter' &&
          draft.value === `/${picked.name}` &&
          (!picked.inputHint || picked.name === 'btw') &&
          !isCoarsePointer()
        ) {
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
  clearImeLock()
  applyTextareaSnapshot(el, before.slice(0, pos) + addition + before.slice(pos), pos + addition.length)
  if (item.status === 'open') inserted.set(item.id, { ...item })
  drawerOpen.value = append
  if (!append) void nextTick(() => el?.focus({ preventScroll: true }))
}

async function stashDraftToScratch() {
  const raw = textareaEl.value?.value ?? draft.value
  if (!raw.trim() || stashing.value || getIsImeComposing()) return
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
        await dispatchCommand('scratch.delete', { id: item.id, version: item.version })
      })
    }
  } catch {
    if (epoch === studio.sessionEpoch) studio.setError(tr('保存失败'))
  } finally {
    stashing.value = false
  }
}

async function cancelTurn() {
  if (!activeThread.value || studio.isActiveThreadReadOnly) return
  await dispatchCommand('thread.cancel', {
    ...(studio.activeOwnerUserId ? { ownerUserId: studio.activeOwnerUserId } : {}),
    threadId: activeThread.value.id,
  })
}

function restoreQueuedDraft(threadId: string, restored: string) {
  if (studio.activeThreadId === threadId) draft.value = [draft.value, restored].filter(Boolean).join('\n\n')
  else {
    const prior = pending.get(threadId) || { text: '', files: [], quotes: [], caret: 0, sources: [] }
    remember(threadId, { ...prior, text: [prior.text, restored].filter(Boolean).join('\n\n') })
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
          :is-shared-thread="isSharedThread"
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
          :probing-agent="studio.probingAgent"
          :refresh-pulse="refreshPulse"
          :model-menu-style="modelMenuStyle"
          :uploading="uploading"
          :can-upload="canUpload"
          :hide-upload="studio.isActiveCanvasReadOnly"
          @select-agent="selectAgent"
          @select-model="selectModel"
          @toggle-default-model="toggleDefaultModel"
          @select-effort="selectThinkingEffort"
          @toggle-default-effort="toggleDefaultEffort"
          @refresh-models="refreshModelOptions"
          @trigger-upload="triggerUploadPicker"
          @open-draft="toggleDrawer()"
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
            <template v-for="f in uploadedFiles" :key="f.path">
              <div v-if="composerThumbUrl(f.path)" class="attach-chip attach-chip--image">
                <button
                  type="button"
                  class="attach-thumb-btn"
                  :title="`${f.path} (${formatFileSize(f.size)})`"
                  @click="studio.openFile(f.path)"
                >
                  <img
                    :src="composerThumbUrl(f.path)"
                    :alt="f.name"
                    class="attach-thumb-img"
                    loading="lazy"
                    decoding="async"
                    @error="markComposerThumbBroken(f.path)"
                  />
                </button>
                <button
                  type="button"
                  class="attach-rm attach-rm--overlay"
                  :title="tr('移除附件')"
                  :aria-label="tr('移除附件')"
                  @click="detach(f)"
                >
                  <X :size="11" />
                </button>
                <button
                  type="button"
                  class="attach-thumb-caption"
                  :title="`${f.path} (${formatFileSize(f.size)})`"
                  @click="studio.openFile(f.path)"
                >
                  <span class="attach-name mono">{{ f.name }}</span>
                </button>
              </div>
              <div v-else class="attach-chip">
                <FileText :size="12" class="attach-ic" />
                <button type="button" class="attach-name" :title="f.path" @click="studio.openFile(f.path)">{{ f.name }}</button>
                <span class="attach-size mono">{{ formatFileSize(f.size) }}</span>
                <button type="button" class="attach-rm" :title="tr('移除附件')" :aria-label="tr('移除附件')" @click="detach(f)">
                  <X :size="11" />
                </button>
              </div>
            </template>
            <button
              v-if="canUpload && !uploading"
              type="button"
              class="attach-add-btn"
              :class="{ 'attach-add-btn--tile': hasImageAttachment }"
              :title="tr('继续添加文件')"
              :aria-label="tr('继续添加文件')"
              @click="triggerUploadPicker"
            >
              <Plus :size="hasImageAttachment ? 17 : 13" />
              <span v-if="hasImageAttachment" class="attach-add-label">{{ tr('添加') }}</span>
            </button>
          </div>

          <div v-if="isSharedThread" class="shared-brainstorm-hint" role="note">
            <Users :size="12.5" class="sbh-ic" />
            <span class="sbh-text">{{ sharedHint }}</span>
            <button
              type="button"
              class="sbh-at-btn"
              :title="tr('提及代理')"
              @click="triggerMentionFromMenu"
            >
              <AtSign :size="11.5" />
              <span>{{ tr('代理') }}</span>
            </button>
          </div>
          <div v-if="!drawerOpen && slashInputHint" class="slash-input-hint" role="status">{{ slashInputHint }}</div>
          <textarea
            ref="textareaEl"
            v-model="draft"
            rows="1"
            class="composer-input" :class="{ 'has-room': isGroupThread && !studio.isMobile }"
            :placeholder="isCollaborator ? tr('发消息，或 @代理 触发 AI…') : tr('输入指令或提问…')"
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
                activeThread?.id, stage.activeSpoke, hasDraftText, composerImpulse, stashing, drawerOpen,
                locale,
                studio.isMobile,
                openMenu,
                uploading,
                isGroupThread,
                isSharedThread,
                canEditThreadAgent,
                currentAgent,
                currentModelLabel,
                currentEffortLabel,
                currentEffortValue,
                modelUpdatedPulse,
                studio.probingAgent,
              ]"
              class="foot-left"
            >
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

                <div v-if="!isGroupThread && canEditThreadAgent && currentAgent" class="menu-anchor mobile-model-anchor">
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
                    </span>
                    <Loader2 v-if="studio.probingAgent" :size="11" class="spin probe-ic" />
                    <ChevronDown v-else :size="11" class="trigger-chev" />
                  </button>
                </div>
              </template>

              <!-- Desktop: Full Agent + Model & Thinking Effort triggers -->
              <template v-else>
                <div v-if="!isGroupThread && canEditThreadAgent && currentAgent" class="menu-anchor">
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

                <div v-if="!isGroupThread && canEditThreadAgent && currentAgent" class="menu-anchor">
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

              <QuickTools v-if="!studio.isMobile" :has-draft="hasDraftText" :drawer-open="drawerOpen" :thread="activeThread" :is-shared="isSharedThread" @mention="insertMention"
                @trigger-mention="triggerMentionFromMenu"
                @draft="toggleDrawer()" @open="openMenu = null" />
              <div v-if="hasDraftText" class="stash-group">
                <button type="button" class="icon-btn stash-chat" :disabled="stashing"
                  :aria-label="tr('记入随记')"
                  :title="shortcutTitle('composer.stash', tr('记入随记'))" @click="stashDraftToScratch">
                  <BookmarkPlus :size="15" /><span>{{ tr('记入随记') }}</span>
                </button>
                <button v-if="!studio.isMobile && stage.activeSpoke !== 'scratch'" type="button"
                  class="icon-btn pick-idea" :aria-expanded="drawerOpen" :aria-label="tr('插入随记')"
                  :title="tr('插入随记')" @click="toggleDrawer()">
                  <ChevronDown :size="13" />
                </button>
              </div>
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
.shared-brainstorm-hint {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 6px;
  padding: 4px 8px 4px 9px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--accent-color) 8%, color-mix(in srgb, var(--glass-tint) 22%, transparent));
  border: 1px solid color-mix(in srgb, var(--accent-color) 18%, transparent);
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.sbh-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.sbh-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sbh-at-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 22px;
  padding: 0 8px;
  border-radius: 99px;
  font-size: var(--ui-font-meta);
  font-weight: 600;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  flex-shrink: 0;
}
.sbh-at-btn:hover {
  background: color-mix(in srgb, var(--accent-color) 20%, transparent);
}
.quotes { max-height: 18dvh; overflow: auto; }
.quote-chip { display:flex; align-items:center; background:var(--accent-soft); border-radius:10px; margin-bottom:4px; }
.quote-chip button { padding:8px; color:var(--ink-secondary); }
.quote-chip button:first-child { flex:1; text-align:left; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }

.stash-group {
  display: flex;
  align-items: center;
  flex-shrink: 0;
  background: var(--accent-soft);
  border-radius: var(--radius-pill);
}
.stash-group .pick-idea { color: var(--accent-color); width: 24px; }
.composer-foot .stash-chat {
  width: auto; min-width: var(--ui-control-h-sm); padding: 0 7px; gap: 4px; flex-shrink: 0;
  font-size: var(--ui-font-sub); color: var(--accent-color); border-radius: var(--radius-pill);
}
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
  align-items: center;
  gap: 7px;
  margin-bottom: 6px;
  max-height: 196px;
  overflow-y: auto;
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
.attach-chip--image {
  position: relative;
  display: inline-flex;
  flex-direction: column;
  align-items: stretch;
  gap: 0;
  width: 96px;
  padding: 0;
  border-radius: 12px;
  overflow: hidden;
  flex-shrink: 0;
}
.attach-thumb-btn {
  display: block;
  width: 100%;
  height: 64px;
  padding: 0;
  overflow: hidden;
  background: color-mix(in srgb, var(--ink-muted) 10%, transparent);
}
.attach-thumb-img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  transition: transform 180ms var(--ease-out);
}
.attach-chip--image:hover .attach-thumb-img {
  transform: scale(1.04);
}
.attach-thumb-caption {
  display: flex;
  align-items: center;
  width: 100%;
  height: 24px;
  padding: 0 6px;
  border-top: 1px solid color-mix(in srgb, var(--glass-inline-code-border) 75%, transparent);
  text-align: left;
}
.attach-chip--image .attach-name {
  max-width: 100%;
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.attach-rm--overlay {
  position: absolute;
  top: 4px;
  right: 4px;
  width: 20px;
  height: 20px;
  background: rgba(15, 23, 42, 0.68);
  color: #ffffff;
  border: 1px solid rgba(255, 255, 255, 0.28);
  backdrop-filter: blur(6px);
  -webkit-backdrop-filter: blur(6px);
  transition: background 130ms var(--ease-out), border-color 130ms var(--ease-out), transform 120ms var(--ease-out);
}
.attach-rm--overlay:hover {
  background: var(--danger);
  border-color: transparent;
  color: #ffffff;
  transform: scale(1.06);
}
.attach-add-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 3px;
  height: calc(28px * var(--ui-scale));
  width: calc(28px * var(--ui-scale));
  border-radius: var(--radius-pill);
  border: 1px dashed color-mix(in srgb, var(--glass-border) 90%, var(--ink-muted));
  background: color-mix(in srgb, var(--glass-tint) 22%, transparent);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
  transition: background 140ms var(--ease-out), border-color 140ms var(--ease-out), color 140ms var(--ease-out);
}
.attach-add-btn:hover {
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 52%, transparent);
  color: var(--accent-color);
}
.attach-add-btn--tile {
  flex-direction: column;
  width: 68px;
  height: 88px;
  border-radius: 12px;
}
.attach-add-label {
  font-size: var(--ui-font-meta);
  font-weight: 500;
  line-height: 1;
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
  .foot-left .stash-chat > span,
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
  .attach-chip--image {
    width: 86px;
  }
  .attach-thumb-btn {
    height: 58px;
  }
  .attach-add-btn--tile {
    width: 62px;
    height: 82px;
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
