import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef, watch } from 'vue'
import type { ThreadSwitchOrigin } from '@/chrome/ambientDirector'
import type { UploadedFile } from '@/kernel/upload'
import type { CanvasLens, ScratchView, SnapshotView } from '@/kernel/types'
import { saveUserPrefs, type UserPrefs } from '@/utils/userPrefs'
import { useAuthStore } from './auth'
import { useStageStore } from './stageStore'

export interface ComposerDraft {
  text: string
  files: UploadedFile[]
  quotes: { text: string; source: string }[]
  caret: number
  sources: ScratchView[]
}

export interface SelectionDraft {
  turnId?: string
  quote: string
  fullText?: string
  surroundingContext?: string
  artifactId: string
  sourceLabel: string
  sourceKind: 'file' | 'thread'
  filePath?: string
  line?: number
  x: number
  y: number
  bottom?: number
}

export interface FileOpenRequest {
  path: string
  expectedVersion?: string
  line?: number
  workspaceId?: string
  nonce: number
}

export const MOBILE_BREAKPOINT = 768

export const useUiStore = defineStore('ui', () => {
  const stage = useStageStore()
  const auth = useAuthStore()

  const lastError = ref('')
  const editRecovery = ref<{ threadId: string; content: string } | null>(null)
  const quoteInsert = ref('')
  const quoteSource = ref('')
  const pendingThreads = ref(new Set<string>())
  const composerDrafts = new Map<string, ComposerDraft>()
  const searchPosition = ref({ query: '', filter: 'all', index: 0, top: 0 })

  const isMobile = ref(typeof window !== 'undefined' ? window.innerWidth <= MOBILE_BREAKPOINT : false)
  const railOpen = ref(typeof window !== 'undefined' ? window.innerWidth >= 900 : true)
  const canvasExpanded = ref(false)

  const canvasOpen = computed<boolean>({
    get: () => stage.activeSpoke === 'canvas',
    set: (val) => {
      if (val) stage.openCanvas(stage.canvasLens)
      else if (stage.activeSpoke === 'canvas') stage.closeSpoke()
    },
  })

  const activeLens = computed<CanvasLens>({
    get: () => stage.canvasLens,
    set: (lens) => {
      stage.canvasLens = lens
    },
  })

  const activeFilePath = ref('')
  const fileOpenRequest = shallowRef<FileOpenRequest | null>(null)
  const activePatchId = ref('')
  const activeSnapshot = shallowRef<SnapshotView | null>(null)

  const settingsOpen = ref(false)
  const searchOpen = ref(false)
  const createGroupOpen = ref(false)
  const workspaceModalOpen = ref(false)
  const workspaceModalTab = ref<'create' | 'mount' | 'manage'>('create')
  const contactsModalOpen = ref(false)
  const settingsSection = ref('account')
  const selectionDraft = shallowRef<SelectionDraft | null>(null)
  const threadSwitchOrigin = shallowRef<ThreadSwitchOrigin | null>(null)

  let prefsHydrated = false
  let viewportCleanup: (() => void) | null = null

  function prefUsername(): string {
    return auth.user?.username || 'default'
  }

  watch([railOpen, canvasOpen, canvasExpanded, activeLens], () => {
    if (!prefsHydrated) return
    if (isMobile.value) {
      saveUserPrefs(prefUsername(), { activeLens: activeLens.value })
      return
    }
    saveUserPrefs(prefUsername(), {
      railOpen: railOpen.value,
      canvasOpen: canvasOpen.value,
      canvasExpanded: canvasExpanded.value,
      activeLens: activeLens.value,
    })
  })

  function hydrateLayoutPrefs(prefs: UserPrefs) {
    if (typeof window !== 'undefined') {
      isMobile.value = window.innerWidth <= MOBILE_BREAKPOINT
    }
    if (!prefsHydrated) {
      if (isMobile.value) {
        railOpen.value = false
        canvasOpen.value = false
      } else {
        if (typeof prefs.railOpen === 'boolean') railOpen.value = prefs.railOpen
        if (typeof prefs.canvasOpen === 'boolean') canvasOpen.value = prefs.canvasOpen
        if (typeof prefs.canvasExpanded === 'boolean') canvasExpanded.value = prefs.canvasExpanded
      }
      if (prefs.activeLens) activeLens.value = prefs.activeLens
      prefsHydrated = true
    }
  }

  function bindViewportListener(onDocumentVisible?: () => void) {
    if (typeof window === 'undefined' || viewportCleanup) return
    const onResize = () => {
      const mobileNow = window.innerWidth <= MOBILE_BREAKPOINT
      if (mobileNow !== isMobile.value) {
        isMobile.value = mobileNow
        if (mobileNow) {
          railOpen.value = false
        }
      }
    }
    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        onDocumentVisible?.()
      }
    }
    window.addEventListener('resize', onResize, { passive: true })
    document.addEventListener('visibilitychange', onVisibilityChange)
    viewportCleanup = () => {
      window.removeEventListener('resize', onResize)
      document.removeEventListener('visibilitychange', onVisibilityChange)
      viewportCleanup = null
    }
  }

  function unbindViewportListener() {
    if (viewportCleanup) {
      viewportCleanup()
    }
  }

  onScopeDispose(unbindViewportListener)

  function setError(msg: string) {
    lastError.value = msg
  }

  function clearError() {
    lastError.value = ''
  }

  function insertQuote(text: string, source = '') {
    quoteSource.value = source
    quoteInsert.value = `> ${text.trim().replace(/\n/g, '\n> ')}\n\n`
  }

  function openWorkspaceModal(tab: 'create' | 'mount' | 'manage' = 'create') {
    workspaceModalTab.value = tab
    workspaceModalOpen.value = true
  }

  function openContactsModal() {
    contactsModalOpen.value = true
  }

  function closeContactsModal() {
    contactsModalOpen.value = false
  }

  function openCanvas(lens: CanvasLens, preview = false) {
    stage.openCanvas(lens, preview)
    if (isMobile.value) {
      railOpen.value = false
    }
  }

  function inspectPatch(id: string) {
    activeSnapshot.value = null
    activePatchId.value = id
    openCanvas('diff')
  }

  function inspectSnapshot(snap: SnapshotView) {
    activePatchId.value = ''
    activeSnapshot.value = snap
    openCanvas('diff')
  }

  function setThreadSwitchOrigin(x: number, y: number) {
    if (!Number.isFinite(x) || !Number.isFinite(y)) return
    threadSwitchOrigin.value = {
      x: Math.max(0, Math.min(1, x)),
      y: Math.max(0, Math.min(1, y)),
      at: Date.now(),
    }
  }

  /**
   * Closes the highest-priority open shell overlay (modals, mobile drawer, compact spoke,
   * or selection bar) via authoritative Vue state. Returns true if an overlay was dismissed.
   */
  function closeTopOverlay(): boolean {
    if (searchOpen.value) {
      searchOpen.value = false
      return true
    }
    if (settingsOpen.value) {
      settingsOpen.value = false
      return true
    }
    if (contactsModalOpen.value) {
      contactsModalOpen.value = false
      return true
    }
    if (workspaceModalOpen.value) {
      workspaceModalOpen.value = false
      return true
    }
    if (createGroupOpen.value) {
      createGroupOpen.value = false
      return true
    }
    if (isMobile.value && railOpen.value) {
      railOpen.value = false
      return true
    }
    if (typeof window !== 'undefined' && window.innerWidth <= 960 && stage.spokeOpen) {
      stage.closeSpoke()
      return true
    }
    if (selectionDraft.value) {
      selectionDraft.value = null
      return true
    }
    return false
  }

  function resetUi() {
    unbindViewportListener()
    prefsHydrated = false
    editRecovery.value = null
    quoteInsert.value = ''
    quoteSource.value = ''
    pendingThreads.value.clear()
    composerDrafts.clear()
    searchPosition.value = { query: '', filter: 'all', index: 0, top: 0 }
    railOpen.value = typeof window === 'undefined' || window.innerWidth >= 900
    canvasExpanded.value = false
    workspaceModalTab.value = 'create'
    activeFilePath.value = ''
    fileOpenRequest.value = null
    activeSnapshot.value = null
    activePatchId.value = ''
    settingsOpen.value = false
    searchOpen.value = false
    createGroupOpen.value = false
    workspaceModalOpen.value = false
    contactsModalOpen.value = false
    settingsSection.value = 'account'
    selectionDraft.value = null
    threadSwitchOrigin.value = null
    stage.reset()
    clearError()
  }

  return {
    lastError,
    editRecovery, quoteInsert, quoteSource, pendingThreads, composerDrafts, searchPosition,
    isMobile,
    railOpen,
    canvasOpen,
    canvasExpanded,
    activeLens,
    activeFilePath,
    fileOpenRequest,
    activeSnapshot,
    activePatchId,
    inspectPatch,
    settingsOpen,
    searchOpen,
    createGroupOpen,
    workspaceModalOpen,
    workspaceModalTab,
    contactsModalOpen,
    settingsSection,
    selectionDraft,
    threadSwitchOrigin,
    hydrateLayoutPrefs,
    bindViewportListener,
    unbindViewportListener,
    setError,
    clearError,
    insertQuote,
    openWorkspaceModal,
    openContactsModal,
    closeContactsModal,
    openCanvas,
    inspectSnapshot,
    setThreadSwitchOrigin,
    closeTopOverlay,
    resetUi,
  }
})
