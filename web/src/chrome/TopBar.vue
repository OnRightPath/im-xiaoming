<script setup lang="ts">
import PersonalTools from './PersonalTools.vue'
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Activity, ArchiveRestore, BookmarkPlus, Check, ChevronDown, FileCode2, Folder, FolderPlus, MessageSquare, MoreHorizontal, PanelLeft, Pencil, Search, Square, TerminalSquare, Wand2 } from 'lucide-vue-next'
import { dispatchCommand } from '@/kernel/protocol'
import type { CanvasLens } from '@/kernel/types'
import { useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { registerCommand } from '@/shortcuts/registry'
import { keyLabel, shortcutTitle } from '@/shortcuts/preferences'

const MonitorPopover = defineAsyncComponent(() => import('@/components/MonitorPopover.vue'))

const studio = useStudioStore()
const stage = useStageStore()
const scratch = useScratchStore()
const wsAnchorEl = ref<HTMLElement | null>(null)
const wsMenuEl = ref<HTMLElement | null>(null)
const wsMenuLeft = ref(0)
const wsPopOpen = ref(false)
const wsSearch = ref('')
const wsSearchEl = ref<HTMLInputElement | null>(null)
const wsMovedPulse = ref(false)
let wsMovedTimer: ReturnType<typeof setTimeout> | null = null

const monAnchorEl = ref<HTMLElement | null>(null)
const monitorOpen = ref(false)
const mobileMoreAnchorEl = ref<HTMLElement | null>(null)
const mobileMoreOpen = ref(false)
const mobileWsExpanded = ref(false)
const segSheen = ref(false)
let segSheenTimer: ReturnType<typeof setTimeout> | null = null
const cancellingRun = ref(false)

const showThreadContext = computed(() => stage.activeSpoke !== 'schedule' || stage.companionOpen)
const showRunActions = computed(
  () => Boolean(studio.activeThread?.running) && stage.spokeOpen && !stage.companionOpen,
)

async function cancelActiveThread() {
  const tid = studio.activeThread?.id
  if (!tid || cancellingRun.value) return
  cancellingRun.value = true
  try {
    await dispatchCommand('thread.cancel', { threadId: tid })
  } finally {
    cancellingRun.value = false
  }
}

const quickLenses = computed<{ id: CanvasLens; label: string; icon: any }[]>(() => [
  { id: 'files', label: tr("文件"), icon: FileCode2 },
  { id: 'terminal', label: tr("终端"), icon: TerminalSquare },
])

const currentThreadWorkspace = computed(() => {
  const wid = studio.activeThread?.workspaceId || studio.activeWorkspace?.id
  if (!wid) return null
  return studio.workspaceById[wid] || studio.activeWorkspace || null
})

const filteredWorkspaces = computed(() => {
  const q = wsSearch.value.trim().toLowerCase()
  return studio.activeWorkspaces.filter(
    (w) => !q || w.name.toLowerCase().includes(q) || w.path.toLowerCase().includes(q),
  )
})

function updateWsMenuPos() {
  const anchor = wsAnchorEl.value
  const barLeft = anchor?.closest('.bar-left') as HTMLElement | null
  if (!anchor || !barLeft) return
  const aRect = anchor.getBoundingClientRect()
  const bRect = barLeft.getBoundingClientRect()
  wsMenuLeft.value = Math.max(0, Math.round(aRect.left - bRect.left))
}

function toggleWsPop() {
  if (!studio.activeThread) return
  wsPopOpen.value = !wsPopOpen.value
  if (wsPopOpen.value) {
    monitorOpen.value = false
    wsSearch.value = ''
    updateWsMenuPos()
    void nextTick(() => wsSearchEl.value?.focus())
  }
}

watch(() => stage.activeSpoke, spoke => {
  if (spoke === 'canvas') monitorOpen.value = false
})

function toggleMonitor() {
  monitorOpen.value = !monitorOpen.value
  if (monitorOpen.value) {
    wsPopOpen.value = false
  }
}

function openMonitorDetail() {
  monitorOpen.value = false
  mobileMoreOpen.value = false
  studio.openCanvas('monitor')
}

function toggleMobileMore() {
  mobileMoreOpen.value = !mobileMoreOpen.value
  if (mobileMoreOpen.value) {
    wsPopOpen.value = false
    monitorOpen.value = false
    mobileWsExpanded.value = false
  }
}

function mobileOpenLens(id: CanvasLens) {
  mobileMoreOpen.value = false
  toggleLens(id)
}

function mobileOpenScratch() {
  mobileMoreOpen.value = false
  stage.openScratch(true)
}

function mobileOpenSearch() {
  mobileMoreOpen.value = false
  studio.searchOpen = true
}

function mobileStartRename() {
  mobileMoreOpen.value = false
  startRename()
}

function mobileRegenerateTitle() {
  mobileMoreOpen.value = false
  void regenerateTitle()
}

async function mobileMoveWorkspace(wsId: string) {
  mobileWsExpanded.value = false
  mobileMoreOpen.value = false
  await moveToWorkspace(wsId)
}

async function moveToWorkspace(wsId: string) {
  wsPopOpen.value = false
  if (!studio.activeThread) return
  const changed = studio.activeThread.workspaceId !== wsId
  await studio.moveThreadWorkspace(studio.activeThread.id, wsId)
  if (changed) {
    wsMovedPulse.value = false
    if (wsMovedTimer) clearTimeout(wsMovedTimer)
    void nextTick(() => {
      wsMovedPulse.value = true
      wsMovedTimer = setTimeout(() => {
        wsMovedPulse.value = false
        wsMovedTimer = null
      }, 640)
    })
  }
}

function openCreateWorkspace() {
  wsPopOpen.value = false
  studio.openWorkspaceModal('create')
}

function openFilesForCurrent() {
  wsPopOpen.value = false
  studio.openCanvas('files')
}

function onDocPointerDown(e: Event) {
  const target = e.target as Node
  if (
    wsPopOpen.value &&
    wsAnchorEl.value &&
    !wsAnchorEl.value.contains(target) &&
    !(wsMenuEl.value && wsMenuEl.value.contains(target))
  ) {
    wsPopOpen.value = false
  }
  if (monitorOpen.value && monAnchorEl.value && !monAnchorEl.value.contains(target)) {
    monitorOpen.value = false
  }
  if (mobileMoreOpen.value && mobileMoreAnchorEl.value && !mobileMoreAnchorEl.value.contains(target)) {
    mobileMoreOpen.value = false
  }
}

function onDocKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    if (wsPopOpen.value) wsPopOpen.value = false
    if (monitorOpen.value) monitorOpen.value = false
    if (mobileMoreOpen.value) mobileMoreOpen.value = false
  }
}

let unregisterTopOverlayCloser: (() => void) | null = null
let unregisterRenameShortcut: (() => void) | null = null
let dismissListenersBound = false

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

watch(
  () => wsPopOpen.value || monitorOpen.value || mobileMoreOpen.value,
  (anyOpen) => {
    setDismissListeners(anyOpen)
  },
)

onMounted(() => {
  unregisterTopOverlayCloser = registerNativeOverlayCloser(() => {
    if (mobileMoreOpen.value) {
      mobileMoreOpen.value = false
      return true
    }
    if (wsPopOpen.value) {
      wsPopOpen.value = false
      return true
    }
    if (monitorOpen.value) {
      monitorOpen.value = false
      return true
    }
    return false
  })
  unregisterRenameShortcut = registerCommand('thread.rename', startRename)
})

onBeforeUnmount(() => {
  unregisterRenameShortcut?.()
  unregisterRenameShortcut = null
  setDismissListeners(false)
  if (unregisterTopOverlayCloser) {
    unregisterTopOverlayCloser()
    unregisterTopOverlayCloser = null
  }
  if (wsMovedTimer) clearTimeout(wsMovedTimer)
  if (segSheenTimer) clearTimeout(segSheenTimer)
})

const editingTitle = ref(false)
const titleDraft = ref('')
const titleInputEl = ref<HTMLInputElement | null>(null)

function startRename() {
  const th = studio.activeThread
  if (!th) return
  titleDraft.value = th.title || ''
  editingTitle.value = true
  void nextTick(() => {
    titleInputEl.value?.focus()
    titleInputEl.value?.select()
  })
}

async function commitRename() {
  if (!editingTitle.value) return
  editingTitle.value = false
  const th = studio.activeThread
  const next = titleDraft.value.trim()
  if (th && next && next !== th.title) {
    await studio.renameThread(th.id, next)
  }
}

function onRenameKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Enter') {
    void commitRename()
  } else if (e.key === 'Escape') {
    editingTitle.value = false
  }
}

async function regenerateTitle() {
  const th = studio.activeThread
  if (!th) return
  await studio.generateThreadTitle(th.id)
}

function toggleLens(id: CanvasLens) {
  monitorOpen.value = false
  if (studio.canvasOpen && studio.activeLens === id) {
    studio.canvasOpen = false
  } else {
    studio.openCanvas(id)
  }
}

const activeQuickLensIdx = computed(() => {
  if (!studio.canvasOpen) return -1
  return quickLenses.value.findIndex((l) => l.id === studio.activeLens)
})

watch(activeQuickLensIdx, (next, prev) => {
  if (next >= 0 && next !== prev) {
    segSheen.value = false
    if (segSheenTimer) clearTimeout(segSheenTimer)
    void nextTick(() => {
      segSheen.value = true
      segSheenTimer = setTimeout(() => {
        segSheen.value = false
        segSheenTimer = null
      }, 400)
    })
  }
})
</script>

<template>
  <!-- Mobile Zen TopBar: iOS 26 / Kyant 3-Island Floating Liquid Glass (Menu Orb · Title Capsule · More Orb) -->
  <header v-if="studio.isMobile" ref="mobileMoreAnchorEl" class="top-bar mobile-top-bar" data-native-drag="true">
    <button
      type="button"
      class="bar-pill-icon top-glass-orb mobile-bar-btn"
      data-native-no-drag="true"
      :title="shortcutTitle('rail.toggle', tr('切换侧边栏'))"
      @click="studio.railOpen = !studio.railOpen"
    >
      <PanelLeft :size="17" />
    </button>

    <div class="mobile-title-wrap">
      <input
        v-if="editingTitle"
        ref="titleInputEl"
        v-model="titleDraft"
        class="title-edit-input mobile-title-input"
        data-native-no-drag="true"
        @keydown="onRenameKeydown"
        @blur="commitRename"
      />
      <div
        v-else-if="showThreadContext"
        class="mobile-title-island"
        data-kyant-glass="topbar"
      >
        <span class="mobile-thread-heading">{{ studio.activeThread?.title || 'im 小明' }}</span>
        <span v-if="!studio.wsConnected" class="reconn-tag">{{ tr("重连") }}</span>
      </div>
    </div>

    <div
      v-if="showRunActions && !editingTitle"
      class="mobile-run-pill"
      data-native-no-drag="true"
    >
      <button
        type="button"
        class="mobile-run-open"
        :title="tr('展开对话')"
        :aria-label="tr('展开对话')"
        @click="stage.toggleCompanion()"
      >
        <MessageSquare :size="14" aria-hidden="true" />
      </button>
      <span class="run-pill-sep" aria-hidden="true" />
      <button
        type="button"
        class="run-pill-stop"
        :disabled="cancellingRun"
        :title="shortcutTitle('thread.stop', tr('停止当前对话运行'))"
        :aria-label="tr('停止当前对话运行')"
        @click="cancelActiveThread"
      >
        <Square :size="9.5" fill="currentColor" />
      </button>
    </div>

    <button
      type="button"
      class="bar-pill-icon top-glass-orb mobile-bar-btn mobile-more-btn"
      :class="{ active: mobileMoreOpen }"
      data-native-no-drag="true"
      :title="tr('更多工具与会话操作')"
      aria-haspopup="menu"
      :aria-expanded="mobileMoreOpen"
      @click="toggleMobileMore"
    >
      <MoreHorizontal :size="18" />
      <span v-if="scratch.openCount > 0 || stage.spokeOpen" class="more-badge-dot" aria-hidden="true" />
    </button>

    <!-- Sleek Frosted Glass Mobile Action Sheet (zero lost features, 1 tap away) -->
    <div v-if="mobileMoreOpen" class="popover-menu mobile-more-menu" role="menu">
      <PersonalTools @open="mobileMoreOpen = false" />
      <div class="mobile-tool-grid">
        <button
          type="button"
          class="mobile-tool-tile"
          :class="{ active: studio.canvasOpen && studio.activeLens === 'files' }"
          @click="mobileOpenLens('files')"
        >
          <FileCode2 :size="16" />
          <span>{{ tr("文件") }}</span>
        </button>
        <button
          type="button"
          class="mobile-tool-tile"
          :class="{ active: studio.canvasOpen && studio.activeLens === 'terminal' }"
          @click="mobileOpenLens('terminal')"
        >
          <TerminalSquare :size="16" />
          <span>{{ tr("终端") }}</span>
        </button>
        <button
          type="button"
          v-if="stage.activeSpoke !== 'scratch'"
          class="mobile-tool-tile"
          :class="{ 'has-items': scratch.openCount > 0 }"
          @click="mobileOpenScratch"
        >
          <BookmarkPlus :size="16" />
          <span>{{ tr("随记") }}<em v-if="scratch.openCount > 0" class="tile-cnt mono">{{ scratch.openCount }}</em></span>
        </button>
        <button
          type="button"
          class="mobile-tool-tile"
          :class="{ active: studio.canvasOpen && studio.activeLens === 'monitor' }"
          @click="openMonitorDetail"
        >
          <Activity :size="16" />
          <span>{{ tr("监测") }}</span>
        </button>
      </div>

      <template v-if="studio.activeThread && currentThreadWorkspace">
        <div class="popover-sep" />
        <button
          type="button"
          class="popover-item mobile-ws-row"
          @click="mobileWsExpanded = !mobileWsExpanded"
        >
          <Folder :size="14" class="ws-opt-ic" />
          <span class="ws-opt-label">{{ tr("目录 ·") }} {{ currentThreadWorkspace.name }}</span>
          <ChevronDown :size="13" class="ws-rebind-chev" :class="{ open: mobileWsExpanded }" />
        </button>
        <div v-if="mobileWsExpanded" class="mobile-ws-list">
          <button
            v-for="w in studio.activeWorkspaces"
            :key="w.id"
            type="button"
            class="popover-item ws-rebind-opt"
            :class="{ selected: w.id === currentThreadWorkspace.id }"
            @click="mobileMoveWorkspace(w.id)"
          >
            <Folder :size="12.5" class="ws-opt-ic" />
            <span class="ws-opt-label">{{ w.name }}</span>
            <Check v-if="w.id === currentThreadWorkspace.id" :size="12.5" class="ws-opt-check" />
          </button>
        </div>
      </template>

      <div class="popover-sep" />
      <div class="mobile-quick-links">
        <button type="button" class="popover-item mobile-link-btn" @click="mobileOpenSearch">
          <Search :size="13.5" />
          <span>{{ tr("搜索") }}</span>
        </button>
        <button v-if="studio.activeThread" type="button" class="popover-item mobile-link-btn" @click="mobileStartRename">
          <Pencil :size="13.5" />
          <span>{{ tr("重命名") }}</span>
        </button>
        <button v-if="studio.activeThread" type="button" class="popover-item mobile-link-btn" @click="mobileRegenerateTitle">
          <Wand2 :size="13.5" />
          <span>{{ tr("AI 标题") }}</span>
        </button>
      </div>

      <button
        v-if="studio.activeThread?.archived"
        type="button"
        class="popover-item mobile-restore-row"
        @click="mobileMoreOpen = false; studio.setThreadArchived(studio.activeThread.id, false)"
      >
        <ArchiveRestore :size="13.5" />
        <span>{{ tr("恢复此已归档会话") }}</span>
      </button>
    </div>
  </header>

  <!-- Desktop Floating Functional Liquid Glass Islands (Kyant / iOS 26 Architecture) -->
  <header
    v-else
    class="top-bar desktop-top-bar"
    :class="{ 'tools-open': wsPopOpen || monitorOpen || editingTitle }"
    data-native-drag="true"
  >
    <div class="bar-left">
      <!-- Island 1: Window Chrome Orb (expands cleanly into 2-btn pill when sidebar collapsed) -->
      <div
        class="top-glass-island top-chrome-island"
        :class="{ expanded: !studio.railOpen }"
        data-native-no-drag="true"
      >
        <button type="button" class="bar-pill-icon" :title="shortcutTitle('rail.toggle', tr('切换侧边栏'))" @click="studio.railOpen = !studio.railOpen">
          <PanelLeft :size="15" />
        </button>

        <template v-if="!studio.railOpen">
          <span class="island-sep" aria-hidden="true" />
          <button
            type="button"
            class="bar-pill-icon"
            :title="tr('全局搜索（{0}）', [keyLabel('search.toggle')])"
            @click="studio.searchOpen = true"
          >
            <Search :size="14" />
          </button>
        </template>
      </div>

      <!-- Island 2: Session Context Crystal Capsule (Directory · Title — adaptive width) -->
      <div
        v-if="showThreadContext"
        class="top-glass-island top-context-island"
        :class="{
          'is-editing': editingTitle,
          'has-ws': Boolean(studio.activeThread && currentThreadWorkspace),
          'has-thread': Boolean(studio.activeThread),
        }"
        data-kyant-glass="topbar"
        data-native-no-drag="true"
      >
        <!-- Quiet Directory Rebind Switcher (popover renders as sibling outside Backdrop Root) -->
        <div v-if="studio.activeThread && currentThreadWorkspace" ref="wsAnchorEl" class="ws-pill-anchor">
          <button
            type="button"
            class="ws-rebind-trigger"
            :class="{ open: wsPopOpen, scratch: currentThreadWorkspace.name === '临时', 'just-moved': wsMovedPulse }"
            :title="tr('当前工作目录：{0}（点击切换/移动对话目录）', [currentThreadWorkspace.path || currentThreadWorkspace.name])"
            @click="toggleWsPop"
          >
            <Folder :size="12" class="ws-rebind-ic" />
            <span class="ws-rebind-name">{{ currentThreadWorkspace.name }}</span>
            <ChevronDown :size="11" class="ws-rebind-chev" />
          </button>
        </div>

        <span
          v-if="studio.activeThread && currentThreadWorkspace"
          class="island-sep title-sep"
          aria-hidden="true"
        />

        <input
          v-if="editingTitle"
          ref="titleInputEl"
          v-model="titleDraft"
          class="title-edit-input"
          @keydown="onRenameKeydown"
          @blur="commitRename"
        />
        <div v-else class="title-group" @dblclick="startRename">
          <span class="thread-heading" :title="tr('双击重命名会话')">
            {{ studio.activeThread?.title || tr("工作台") }}
          </span>
          <span v-if="studio.activeThread" class="title-edit-actions">
            <button
              type="button"
              class="title-edit-btn"
        :title="shortcutTitle('thread.rename', tr('重命名会话'))"
              @click="startRename"
            >
              <Pencil :size="12" />
            </button>
            <button
              type="button"
              class="title-edit-btn"
              :title="tr('让 AI 重新总结会话标题')"
              @click="regenerateTitle"
            >
              <Wand2 :size="12" />
            </button>
          </span>
        </div>
      </div>

      <!-- Directory Rebind Popover (sibling of .top-context-island so live Kyant backdrop-filter refracts page freely) -->
      <div
        v-if="wsPopOpen && studio.activeThread && currentThreadWorkspace"
        ref="wsMenuEl"
        class="popover-menu ws-rebind-menu"
        :style="{ left: `${wsMenuLeft}px` }"
        data-native-no-drag="true"
      >
        <div class="ws-rebind-head">
          <span class="popover-label">{{ tr("工作目录") }}</span>
          <span class="ws-rebind-hint">{{ tr("切换后保留全部对话历史") }}</span>
        </div>
        <div v-if="studio.activeWorkspaces.length > 6" class="ws-rebind-search">
          <Search :size="11.5" class="ws-rebind-search-ic" />
          <input
            ref="wsSearchEl"
            v-model="wsSearch"
            class="ws-rebind-search-input"
            :placeholder="tr('过滤目录…')"
          />
        </div>
        <div class="ws-rebind-scroll">
          <button
            v-for="w in filteredWorkspaces"
            :key="w.id"
            type="button"
            class="popover-item ws-rebind-opt"
            :class="{ selected: w.id === currentThreadWorkspace.id }"
            @click="moveToWorkspace(w.id)"
          >
            <Folder :size="12.5" class="ws-opt-ic" />
            <span class="ws-opt-label">{{ w.name }}</span>
            <Check v-if="w.id === currentThreadWorkspace.id" :size="12.5" class="ws-opt-check" />
          </button>
        </div>
        <div class="popover-sep" />
        <button type="button" class="popover-item ws-rebind-foot" @click="openFilesForCurrent">
          <FileCode2 :size="12.5" />
          <span>{{ tr("在右侧查看目录文件") }}</span>
        </button>
        <button type="button" class="popover-item ws-rebind-foot" @click="openCreateWorkspace">
          <FolderPlus :size="12.5" />
          <span>{{ tr("新建项目…") }}</span>
        </button>
      </div>

      <!-- Keep conversation controls reachable while the composer is hidden. -->
      <div
        v-if="showRunActions && !editingTitle"
        class="thread-run-pill"
        data-native-no-drag="true"
      >
        <button
          type="button"
          class="run-pill-main"
          :title="tr('展开对话')"
          :aria-label="tr('展开对话')"
          @click="stage.toggleCompanion()"
        >
          <MessageSquare :size="14" aria-hidden="true" />
        </button>
        <span class="run-pill-sep" aria-hidden="true" />
        <button
          type="button"
          class="run-pill-stop"
          :disabled="cancellingRun"
          :title="shortcutTitle('thread.stop', tr('停止当前对话运行'))"
          :aria-label="tr('停止当前对话运行')"
          @click="cancelActiveThread"
        >
          <Square :size="9.5" fill="currentColor" />
        </button>
      </div>

      <button
        v-if="studio.activeThread?.archived"
        type="button"
        class="archived-restore-pill"
        data-native-no-drag="true"
        :title="tr('点击恢复到活跃会话列表（发送新消息也会自动恢复）')"
        @click="studio.setThreadArchived(studio.activeThread.id, false)"
      >
        <ArchiveRestore :size="12" />
        <span>{{ tr("已归档 · 恢复") }}</span>
      </button>

      <span v-if="!studio.wsConnected" class="reconn-tag">{{ tr("重连中") }}</span>
    </div>

    <!-- Island 3: Unified 32px Liquid Glass Workbench Tools Cluster -->
    <div v-if="stage.activeSpoke !== 'canvas'" class="bar-right" data-native-no-drag="true">
      <PersonalTools />
      <button
        type="button"
        v-if="stage.spokeOpen && !stage.companionOpen && stage.activeSpoke !== 'scratch'"
        class="scratch-entry-pill"
        :class="{ 'has-items': scratch.openCount > 0 }"
        :title="tr('随记 ({0})', [keyLabel('scratch.toggle')])"
        @click="stage.toggleScratch()"
      >
        <BookmarkPlus :size="13.5" />
        <span v-if="scratch.openCount > 0" class="scratch-cnt mono">{{ scratch.openCount }}</span>
      </button>

      <div class="lens-seg" :class="{ 'has-active': activeQuickLensIdx >= 0 }">
        <span
          class="seg-slider"
          :class="{ 'sheen-sweep': segSheen }"
          aria-hidden="true"
          :style="{
            width: `calc((100% - 6px) / ${quickLenses.length})`,
            transform: `translateX(${Math.max(0, activeQuickLensIdx) * 100}%)`,
            opacity: activeQuickLensIdx >= 0 ? 1 : 0,
          }"
        />
        <button
          v-for="l in quickLenses"
          :key="l.id"
          type="button"
          class="seg-btn"
          :title="shortcutTitle(l.id === 'files' ? 'canvas.files' : 'canvas.terminal', l.label)"
          :class="{ active: studio.canvasOpen && studio.activeLens === l.id }"
          @click="toggleLens(l.id)"
        >
          <component :is="l.icon" :size="13" />
          <span>{{ l.label }}</span>
        </button>
      </div>

      <div ref="monAnchorEl" class="mon-anchor">
        <button
          type="button"
          class="bar-pill-icon top-glass-orb mon-trigger"
          :class="{ active: monitorOpen || (studio.canvasOpen && studio.activeLens === 'monitor') }"
          :title="tr('服务器监测')"
          aria-haspopup="dialog"
          :aria-expanded="monitorOpen"
          @click="toggleMonitor"
        >
          <Activity :size="14" />
        </button>
        <MonitorPopover
          v-if="monitorOpen"
          @close="monitorOpen = false"
          @open-detail="openMonitorDetail"
        />
      </div>
    </div>
  </header>
</template>

<style scoped>
/* Floating Kyant Liquid Glass Functional Islands — open transparent gaps serve as
   macOS native drag regions while scrolled messages pass sharply underneath to refract! */
.top-bar {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: calc(var(--topbar-height) + var(--safe-top));
  padding: var(--safe-top) max(14px, var(--safe-right)) 0 max(12px, var(--safe-left));
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  background: transparent;
  border-bottom: none;
  box-shadow: none;
  flex-shrink: 0;
  z-index: 20;
}

.bar-left {
  position: relative;
  flex: 1;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  overflow: visible;
}

/* Shared Floating Kyant Crystal Capsule Island (overflow:visible preserves nested popovers!) */
.top-glass-island {
  position: relative;
  display: inline-flex;
  align-items: center;
  height: var(--ui-control-h);
  border-radius: var(--radius-pill);
  background: var(--glass-topbar-island-bg);
  background-clip: padding-box;
  border: none;
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
  overflow: visible;
  transition:
    box-shadow 180ms var(--ease-liquid),
    background 160ms var(--ease-out);
}

.top-chrome-island {
  padding: 2px;
  gap: 2px;
  flex-shrink: 0;
}

.top-context-island {
  gap: 5px;
  padding: 0 15px;
  min-width: 0;
  max-width: min(620px, 100%);
  flex: 0 1 auto;
  transition:
    box-shadow 180ms var(--ease-liquid),
    background 160ms var(--ease-out);
}
.top-context-island.has-ws {
  padding-left: 5px;
}
.top-context-island.is-editing {
  padding-right: 4px;
}
.top-context-island.is-editing:not(.has-ws) {
  padding-left: 4px;
}

.island-sep {
  width: 1px;
  height: 14px;
  background: color-mix(in srgb, var(--ink-muted) 24%, transparent);
  flex-shrink: 0;
  margin: 0 2px;
}

/* Circular Floating Crystal Orb (Monitor / Mobile Menu / Mobile More) */
.top-glass-orb {
  position: relative;
  width: var(--ui-control-h) !important;
  height: var(--ui-control-h) !important;
  border-radius: 50% !important;
  background: var(--glass-topbar-island-bg) !important;
  background-clip: padding-box;
  box-shadow: var(--glass-seg-track-shadow) !important;
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
}
.top-glass-orb:hover {
  background: var(--glass-pill-bg-hover) !important;
  box-shadow: var(--glass-pill-shadow-hover) !important;
  color: var(--accent-color) !important;
}
.top-glass-orb.active {
  background: var(--glass-pill-active-bg) !important;
  color: var(--accent-color) !important;
}

.bar-pill-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(var(--ui-control-h) - 4px);
  height: calc(var(--ui-control-h) - 4px);
  border-radius: 50%;
  background: transparent;
  border: none;
  box-shadow: none;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
  transition:
    background 140ms var(--ease-out),
    color 140ms var(--ease-out),
    box-shadow 170ms var(--ease-liquid),
    transform 160ms var(--ease-liquid),
    filter 150ms var(--ease-out);
}
.bar-pill-icon:hover {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: var(--glass-seg-item-hover);
}
.bar-pill-icon.active {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}
.bar-pill-icon:active,
.bar-pill-icon[data-pressed='true'] {
  filter: brightness(1.07);
  color: var(--accent-color);
  box-shadow: var(--glass-refract-rim), var(--glass-refract-glow);
  transition-duration: 80ms;
}

.ws-pill-anchor {
  position: relative;
  flex-shrink: 0;
}
.ws-rebind-trigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: calc(var(--ui-control-h) - 6px);
  padding: 0 9px 0 10px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-control);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: transparent;
  transition:
    background 140ms var(--ease-out),
    color 140ms var(--ease-out),
    box-shadow 170ms var(--ease-liquid),
    filter 150ms var(--ease-out);
}
.ws-rebind-trigger:active {
  filter: brightness(1.07);
  color: var(--accent-color);
  box-shadow: var(--glass-refract-rim), var(--glass-refract-glow);
  transition-duration: 80ms;
}
.ws-rebind-trigger:hover,
.ws-rebind-trigger.open {
  background: color-mix(in srgb, var(--glass-tint) 36%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-rebind-trigger.just-moved {
  animation: wsMovedGlow 620ms var(--ease-liquid);
}
@keyframes wsMovedGlow {
  0% {
    background: color-mix(in srgb, var(--accent-color) 20%, transparent);
    color: var(--accent-color);
    box-shadow: var(--glass-refract-rim), var(--glass-refract-glow);
  }
  100% {
    background: transparent;
    box-shadow: none;
  }
}
.ws-rebind-trigger.scratch {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ws-rebind-ic {
  opacity: 0.78;
  flex-shrink: 0;
}
.ws-rebind-name {
  max-width: 116px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ws-rebind-chev {
  opacity: 0.65;
  flex-shrink: 0;
  transition: transform 200ms var(--ease-liquid);
}
.ws-rebind-trigger.open .ws-rebind-chev {
  transform: rotate(180deg);
}
.ws-rebind-menu {
  position: absolute;
  top: calc(100% + 7px);
  left: 0;
  width: min(calc(284px * var(--ui-scale)), calc(100vw - 24px));
  max-height: min(65vh, 420px);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  z-index: 40;
}
.ws-rebind-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding-right: 6px;
}
.ws-rebind-hint {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.9;
}
.ws-rebind-search {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 5px 9px 7px;
  border-bottom: 1px solid var(--glass-border);
  margin-bottom: 4px;
}
.ws-rebind-search-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.ws-rebind-search-input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  font-size: var(--ui-font-control);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-rebind-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.ws-rebind-opt {
  gap: 8px;
}
.ws-opt-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ws-opt-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: left;
}
.ws-opt-check {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ws-rebind-foot {
  font-size: var(--ui-font-menu);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.title-group {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 0;
  min-width: 0;
}

.thread-heading {
  font-size: var(--ui-font-title);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: var(--vibrancy-text-etch);
  letter-spacing: -0.01em;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: text;
}

/* Keep .top-context-island layout width invariant on hover so Kyant 3-channel
   refraction maps never trigger ResizeObserver re-bakes or TopBar reflows. */
.title-edit-actions {
  position: absolute;
  right: -7px;
  top: 50%;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px 3px 2px 14px;
  border-radius: var(--radius-pill);
  background: linear-gradient(
    90deg,
    transparent 0%,
    color-mix(in srgb, var(--glass-topbar-island-bg) 92%, var(--bg-canvas, transparent)) 26%,
    color-mix(in srgb, var(--glass-topbar-island-bg) 96%, var(--bg-canvas, transparent)) 100%
  );
  opacity: 0;
  pointer-events: none;
  transform: translate3d(4px, -50%, 0);
  transition:
    opacity 140ms var(--ease-out),
    transform 160ms var(--ease-liquid);
}
.top-context-island:hover .title-edit-actions,
.top-context-island:focus-within .title-edit-actions {
  opacity: 1;
  pointer-events: auto;
  transform: translate3d(0, -50%, 0);
}

.title-edit-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28px * var(--ui-scale));
  height: calc(28px * var(--ui-scale));
  border-radius: 50%;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.9;
  flex-shrink: 0;
  transition:
    opacity 140ms var(--ease-out),
    background 140ms var(--ease-out),
    color 140ms var(--ease-out);
}
.title-edit-btn:hover {
  opacity: 1 !important;
  background: var(--glass-seg-item-hover);
  color: var(--accent-color);
}

.title-edit-input {
  height: calc(var(--ui-control-h) - 6px);
  min-width: 160px;
  max-width: 340px;
  padding: 0 10px;
  border-radius: var(--radius-pill);
  border: 1px solid color-mix(in srgb, var(--accent-color) 65%, var(--glass-border-strong));
  background: color-mix(in srgb, var(--bg-surface) 88%, transparent);
  box-shadow: 0 0 0 2.5px color-mix(in srgb, var(--accent-color) 18%, transparent);
  color: var(--ink-primary);
  font-size: var(--ui-font-control);
  font-weight: 500;
  outline: none;
}

.archived-restore-pill {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: var(--ui-control-h);
  padding: 0 13px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-control);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-topbar-island-bg);
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
  border: none;
  transition: color 140ms var(--ease-out), background 140ms var(--ease-out);
}
.archived-restore-pill:hover {
  color: var(--accent-color);
  background: var(--glass-pill-bg-hover);
}

.reconn-tag {
  font-size: var(--ui-font-meta);
  font-weight: 500;
  color: var(--warn);
  background: var(--warn-soft);
  border: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
  padding: 3px 9px;
  border-radius: var(--radius-pill);
  white-space: nowrap;
}

.thread-run-pill {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  height: var(--ui-control-h);
  padding-right: 5px;
  border-radius: var(--radius-pill);
  background: var(--glass-topbar-island-bg);
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
  overflow: hidden;
}
.run-pill-main {
  display: inline-flex;
  align-items: center;
  height: 100%;
  padding: 0 10px 0 11px;
  border-radius: var(--radius-pill) 0 0 var(--radius-pill);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  overflow: hidden;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.run-pill-main:hover {
  background: var(--glass-seg-item-hover);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.run-pill-sep {
  width: 1px;
  height: 14px;
  background: color-mix(in srgb, var(--glass-border) 78%, transparent);
  flex-shrink: 0;
  margin: 0 2px;
}
.run-pill-stop {
  width: calc(24px * var(--ui-scale));
  height: calc(24px * var(--ui-scale));
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.run-pill-stop:hover:not(:disabled) {
  background: var(--danger-soft);
  color: var(--danger);
}
.run-pill-stop:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.bar-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.mon-anchor {
  position: relative;
  flex-shrink: 0;
}

/* Kyant LiquidBottomTabs Refractive Segmented Capsule (unified island height) */
.lens-seg {
  position: relative;
  display: inline-grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: center;
  height: var(--ui-control-h);
  padding: 3px;
  border-radius: var(--radius-pill);
  background: var(--glass-topbar-island-bg);
  border: none;
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
  flex-shrink: 0;
}

.seg-slider {
  position: absolute;
  top: 3px;
  bottom: 3px;
  left: 3px;
  border-radius: var(--radius-pill);
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  pointer-events: none;
  overflow: hidden;
  z-index: 0;
  transition:
    transform 260ms cubic-bezier(0.22, 1.16, 0.36, 1),
    opacity 150ms var(--ease-out);
  will-change: transform, opacity;
}
.seg-slider::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
  background: radial-gradient(
    circle 120% at 50% 35%,
    var(--kyant-glow-color) 0%,
    transparent 74%
  );
  mix-blend-mode: plus-lighter;
  opacity: 0;
  pointer-events: none;
}
.seg-slider.sheen-sweep::after {
  animation: segSliderLiquidPulse 380ms var(--ease-liquid);
}
@keyframes segSliderLiquidPulse {
  0% {
    opacity: 0.95;
  }
  100% {
    opacity: 0;
  }
}

.seg-btn {
  position: relative;
  z-index: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: calc(var(--ui-control-h) - 6px);
  padding: 0 13px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-control);
  font-weight: 500;
  background: transparent;
  border: none;
  box-shadow: none;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  white-space: nowrap;
  transition:
    background 140ms var(--ease-out),
    color 140ms var(--ease-out),
    filter 140ms var(--ease-out);
}
.seg-btn:hover:not(.active) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: var(--glass-seg-item-hover);
}
.seg-btn:active,
.seg-btn[data-pressed='true'] {
  filter: brightness(1.06);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  transition-duration: 75ms;
}
.seg-btn.active {
  color: var(--accent-color);
  font-weight: 600;
}

.scratch-entry-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  min-width: var(--ui-control-h);
  height: var(--ui-control-h);
  padding: 0 12px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-control);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-topbar-island-bg);
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
  white-space: nowrap;
  flex-shrink: 0;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), transform 160ms var(--ease-liquid);
}
.scratch-entry-pill:hover {
  background: var(--glass-pill-active-bg);
  color: var(--accent-color);
}
.scratch-entry-pill.has-items {
  color: var(--accent-color);
}
.scratch-cnt {
  font-size: var(--ui-font-meta);
}

@media (max-width: 768px) {
  .mobile-top-bar {
    gap: 8px;
    padding: var(--safe-top) max(12px, var(--safe-right)) 0 max(12px, var(--safe-left));
  }
  .mobile-bar-btn.top-glass-orb {
    width: var(--ui-control-h) !important;
    height: var(--ui-control-h) !important;
    border-radius: 50% !important;
  }
  .mobile-title-wrap {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    justify-content: center;
  }
  .mobile-title-island {
    position: relative;
    max-width: 100%;
    height: var(--ui-control-h);
    padding: 0 16px;
    border-radius: var(--radius-pill);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    background: var(--glass-topbar-island-bg);
    background-clip: padding-box;
    box-shadow: var(--glass-seg-track-shadow);
    backdrop-filter: var(--glass-blur-pill);
    -webkit-backdrop-filter: var(--glass-blur-pill);
    color: var(--vibrancy-text-primary, var(--ink-primary));
    transition: background 140ms var(--ease-out), transform 160ms var(--ease-liquid);
  }
  .mobile-thread-heading {
    font-size: var(--ui-font-title);
    font-weight: 600;
    letter-spacing: -0.015em;
    color: var(--vibrancy-text-primary, var(--ink-primary));
    text-shadow: var(--vibrancy-text-etch);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .mobile-more-btn {
    position: relative;
  }
  .mobile-run-pill {
    display: inline-flex;
    align-items: center;
    flex-shrink: 0;
    height: var(--ui-control-h);
    padding-right: 5px;
    border-radius: var(--radius-pill);
    background: var(--glass-topbar-island-bg);
    box-shadow: var(--glass-seg-track-shadow);
    backdrop-filter: var(--glass-blur-pill);
    -webkit-backdrop-filter: var(--glass-blur-pill);
    overflow: hidden;
  }
  .mobile-run-open {
    display: inline-flex;
    align-items: center;
    height: 100%;
    padding: 0 8px 0 9px;
    color: var(--vibrancy-text-secondary, var(--ink-secondary));
  }
  .mobile-run-open:active {
    background: var(--glass-seg-item-hover);
  }
  .more-badge-dot {
    position: absolute;
    top: 7px;
    right: 7px;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent-color);
  }
  .mobile-more-menu {
    position: absolute;
    top: calc(100% + 4px);
    left: max(10px, var(--safe-left));
    right: max(10px, var(--safe-right));
    width: auto;
    padding: 9px;
    z-index: 45;
  }
  .mobile-tool-grid {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 7px;
  }
  .mobile-tool-tile {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 5px;
    min-height: calc(62px * var(--ui-scale));
    padding: 8px 4px;
    border-radius: 12px;
    font-size: var(--ui-font-control);
    font-weight: 500;
    color: var(--vibrancy-text-primary, var(--ink-primary));
    background: color-mix(in srgb, var(--glass-tint) 26%, transparent);
    border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
    transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
  }
  .mobile-tool-tile.active,
  .mobile-tool-tile.has-items {
    color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 11%, transparent);
    border-color: color-mix(in srgb, var(--accent-color) 28%, transparent);
  }
  .tile-cnt {
    font-style: normal;
    margin-left: 3px;
    font-size: var(--ui-font-meta);
    opacity: 0.92;
  }
  .mobile-ws-row {
    gap: 8px;
    font-size: var(--ui-font-menu);
  }
  .mobile-ws-row .ws-rebind-chev.open {
    transform: rotate(180deg);
  }
  .mobile-ws-list {
    max-height: 32dvh;
    overflow-y: auto;
    padding-left: 6px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .mobile-quick-links {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 6px;
  }
  .mobile-link-btn {
    justify-content: center;
    gap: 5px;
    font-size: var(--ui-font-control);
    padding: 9px 6px;
  }
  .mobile-restore-row {
    margin-top: 4px;
    justify-content: center;
    color: var(--accent-color);
    font-size: var(--ui-font-control);
  }
  .title-edit-input {
    min-width: 0;
    width: 100%;
    max-width: 100%;
    height: calc(var(--ui-control-h) - 4px);
    font-size: max(16px, var(--ui-font-title));
  }
}

@media (max-width: 680px) {
  .top-bar {
    gap: 6px;
    padding-left: max(8px, var(--safe-left));
    padding-right: max(8px, var(--safe-right));
  }
  .bar-left {
    gap: 5px;
    min-width: 0;
  }
  .bar-right {
    gap: 5px;
  }
  .top-context-island {
    gap: 3px;
    padding: 0 10px;
  }
  .top-context-island.has-ws {
    padding-left: 4px;
  }
  .island-sep {
    margin: 0 1px;
  }
  .bar-pill-icon {
    width: calc(var(--ui-control-h) - 4px);
    height: calc(var(--ui-control-h) - 4px);
  }
  .ws-rebind-trigger {
    padding: 0 6px 0 7px;
  }
  .ws-rebind-name {
    max-width: 84px;
  }
  .title-group {
    min-width: 0;
    overflow: hidden;
  }
  .reconn-tag {
    flex-shrink: 0;
    font-size: var(--ui-font-meta);
    padding: 2px 7px;
  }
  .seg-btn {
    width: calc(var(--ui-control-h) - 2px);
    height: calc(var(--ui-control-h) - 6px);
    padding: 0;
    justify-content: center;
  }
  .seg-btn span {
    display: none;
  }
  .title-edit-input {
    min-width: 0;
    flex: 1;
    max-width: 100%;
    height: calc(var(--ui-control-h) - 6px);
    font-size: max(16px, var(--ui-font-title));
  }
}

@media (hover: none) {
  .top-context-island.has-thread {
    padding-right: 6px;
  }
  .title-edit-btn {
    opacity: 0.68;
    width: 26px;
    height: 26px;
    margin-left: 2px;
    pointer-events: auto;
  }
  .bar-pill-icon:hover,
  .seg-btn:hover {
    transform: none;
  }
}
</style>
