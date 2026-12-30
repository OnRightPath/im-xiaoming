<script setup lang="ts">
import { computed, defineAsyncComponent, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  ChevronsUpDown,
  Eye,
  Folder,
  FolderPlus,
  GitBranch,
  HardDrive,
  Layers,
  LogOut,
  Moon,
  Pin,
  Search,
  Settings,
  Share2,
  SquarePen,
  Sun,
  Trash2,
  Users,
  X,
} from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import MemberAvatar from '@/components/MemberAvatar.vue'
import PersonalTools from './PersonalTools.vue'
import { useI18n } from '@/i18n'
import { turnStopLabel } from '@/kernel/turnStatus'
import type { ThreadView, WorkspaceView } from '@/kernel/types'
import { keyLabel } from '@/shortcuts/preferences'
import { useAuthStore } from '@/stores/auth'
import { isSharedWsKey, SHARED_THREADS_FILTER_KEY, sharedWsKey } from '@/stores/shareModule'
import { useStudioStore } from '@/stores/studio'
import { useUiStore } from '@/stores/uiStore'
import { compareIsoDesc, formatShortTime } from '@/utils/formatters'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { useRailThreadActions } from './useRailThreadActions'

const SharePopover = defineAsyncComponent(() => import('@/components/SharePopover.vue'))

const DEFAULT_RECENT_LIMIT = 8
const EXPAND_STEP = 12

const auth = useAuthStore()
const { t: tr, locale } = useI18n()
const studio = useStudioStore()
const uiState = useUiStore()
const railEl = ref<HTMLElement | null>(null)
const wsSearchInputEl = ref<HTMLInputElement | null>(null)

const wsMenuOpen = ref(false)
const wsSearch = ref('')
const showArchivedInMenu = ref(false)
const showArchivedThreads = ref(false)
const userMenuOpen = ref(false)
const recentLimit = ref(DEFAULT_RECENT_LIMIT)
const themeFlipping = ref(false)
const shareTargetWs = ref<WorkspaceView | null>(null)
const shareTargetAnchorEl = ref<HTMLElement | null>(null)
let themeFlipTimer: ReturnType<typeof setTimeout> | null = null
let disposed = false

const isAllMode = computed(() => !studio.railFilterWorkspaceId)
const isSharedThreadsFilter = computed(() => studio.railFilterWorkspaceId === SHARED_THREADS_FILTER_KEY)
const isSharedWsFilter = computed(() => isSharedWsKey(studio.railFilterWorkspaceId))

function canShareWorkspace(w: WorkspaceView): boolean {
  if (w.id === 'ws-default') return false
  const meta = studio.ownShares.workspaces[w.id]
  return meta ? meta.canShare : true
}

function shareDisabledReason(w: WorkspaceView): string {
  if (w.id === 'ws-default') return tr('默认工作区不支持共享')
  return tr('仅管理员可共享宿主机目录')
}

function openWorkspaceShare(w: WorkspaceView, e: MouseEvent) {
  if (!canShareWorkspace(w)) return
  if (shareTargetWs.value?.id === w.id) {
    shareTargetWs.value = null
    shareTargetAnchorEl.value = null
    return
  }
  shareTargetWs.value = w
  shareTargetAnchorEl.value = e.currentTarget as HTMLElement | null
}

function closeWorkspaceShare() {
  shareTargetWs.value = null
  shareTargetAnchorEl.value = null
}

function closeRailOnMobile() {
  if (studio.isMobile) {
    studio.railOpen = false
  }
}

const {
  pinTapId,
  ackingIds,
  archivingIds,
  confirmDeleteId,
  clearConfirmDelete,
  togglePin,
  acknowledgeThread,
  setThreadArchived,
  onClickArchivedDelete,
  captureSwitchOrigin,
  onSelectThread,
  onCreateDirectThread,
} = useRailThreadActions({
  isAllMode,
  closeRailOnMobile,
})

const filteredWorkspaceObj = computed(() =>
  studio.railFilterWorkspaceId
    ? studio.workspaceById[studio.railFilterWorkspaceId] || null
    : null,
)

// Reset pagination cap when switching directory filter
watch(
  () => studio.railFilterWorkspaceId,
  () => {
    recentLimit.value = DEFAULT_RECENT_LIMIT
  },
)

const filteredActiveWorkspaces = computed(() => {
  const q = wsSearch.value.trim().toLowerCase()
  return studio.activeWorkspaces.filter(
    (w) => !q || w.name.toLowerCase().includes(q) || w.path.toLowerCase().includes(q),
  )
})

const filteredArchivedWorkspaces = computed(() => {
  const q = wsSearch.value.trim().toLowerCase()
  return studio.archivedWorkspaces.filter(
    (w) => !q || w.name.toLowerCase().includes(q) || w.path.toLowerCase().includes(q),
  )
})

const archivedSectionOpen = computed(() =>
  showArchivedInMenu.value || (Boolean(wsSearch.value.trim()) && filteredArchivedWorkspaces.value.length > 0),
)

const filteredSharedWorkspaces = computed(() => {
  const q = wsSearch.value.trim().toLowerCase()
  return studio.sharedWorkspaces.filter(
    (w) =>
      !q ||
      w.name.toLowerCase().includes(q) ||
      (w.ownerName || '').toLowerCase().includes(q) ||
      (w.ownerUsername || '').toLowerCase().includes(q),
  )
})

const hasSharedSection = computed(
  () => filteredSharedWorkspaces.value.length > 0 || (studio.threadOnlySharedThreads.length > 0 && !wsSearch.value.trim()),
)

const filteredWorkspaceLabel = computed(() => {
  if (isAllMode.value) return tr('全部')
  if (isSharedThreadsFilter.value) return tr('共享会话')
  return filteredWorkspaceObj.value?.name || tr('默认工作区')
})

const totalRunningCount = computed(() =>
  studio.allActiveThreads.filter((t) => t.running).length,
)

const totalUnreviewedCount = computed(() =>
  studio.allActiveThreads.filter((t) => studio.isThreadUnreviewed(t)).length,
)

const scopedActiveThreads = computed(() =>
  isAllMode.value ? studio.allActiveThreads : studio.workspaceThreads,
)

const scopedArchivedThreads = computed(() =>
  isAllMode.value ? studio.allArchivedThreads : studio.archivedWorkspaceThreads,
)

const archivedThreadsOpen = computed(() => showArchivedThreads.value)

// Isolate 60Hz `projected.lastSeq` tracking inside this tiny popover row component so
// opening the user menu during active streaming never re-renders the entire LeftRail thread list.
const UserMenuUsage = defineComponent({
  name: 'UserMenuUsage',
  setup() {
    return () =>
      h('div', { class: 'user-usage-row mono' }, [
        h('span', studio.projected.usage.unpriced24hTurns ? tr('未完整') : `24h $${studio.projected.usage.costDailyUsd.toFixed(3)}`),
        h('span', `seq #${studio.projected.lastSeq}`),
      ])
  },
})

// Attention group: running first, then unreviewed (newest first). Zero duplication with recent list.
const attentionThreads = computed(() => {
  const list = scopedActiveThreads.value.filter((t) => t.running || studio.isThreadUnreviewed(t))
  return list.slice().sort((a, b) => {
    if (a.running !== b.running) return a.running ? -1 : 1
    return compareIsoDesc(a.lastCompletedAt || a.updatedAt, b.lastCompletedAt || b.updatedAt)
  })
})

const attentionUnreviewedIds = computed(() =>
  attentionThreads.value.filter((t) => studio.isThreadUnreviewed(t)).map((t) => t.id),
)

const recentThreads = computed(() => {
  const attnIds = new Set(attentionThreads.value.map((t) => t.id))
  return scopedActiveThreads.value.filter((t) => !attnIds.has(t.id))
})

// Capped recent stream: keeps sidebar calm & scannable; active thread always stays visible.
const visibleRecentThreads = computed(() => {
  const list = recentThreads.value
  if (list.length <= recentLimit.value) {
    return list
  }
  const sliced = list.slice(0, recentLimit.value)
  const activeId = studio.activeThreadId
  if (activeId && !sliced.some((t) => t.id === activeId)) {
    const activeMatch = list.find((t) => t.id === activeId)
    if (activeMatch) {
      return [...sliced.slice(0, Math.max(1, recentLimit.value - 1)), activeMatch]
    }
  }
  return sliced
})

const hiddenRecentCount = computed(() =>
  Math.max(0, recentThreads.value.length - visibleRecentThreads.value.length),
)

// When filtered to a single directory, surface a 1-line conditional alert ONLY if other directories need attention.
const externalAttentionSummary = computed(() => {
  if (isAllMode.value) return null
  const running = studio.otherRunningThreads.length
  const unreviewed = studio.otherUnreviewedThreads.length
  if (running === 0 && unreviewed === 0) return null
  return { running, unreviewed }
})

function workspaceNameOf(wsId?: string, thread?: ThreadView) {
  if (thread && !studio.isOwnThread(thread)) {
    const owner = thread.ownerName || thread.ownerUsername || tr('家庭成员')
    const sharedKey = thread.ownerUserId ? sharedWsKey(thread.ownerUserId, thread.workspaceId) : ''
    const wsName = thread.workspaceName || (sharedKey ? studio.sharedWorkspaceByKey[sharedKey]?.name : '') || ''
    return wsName ? `${owner} · ${wsName}` : tr('由 {0} 共享', [owner])
  }
  if (!wsId) return tr("默认工作区")
  return studio.workspaceById[wsId]?.name || wsId
}

function findAgent(id?: string) {
  if (!id) return null
  return studio.agentById.get(id) || null
}

function statusLabelOf(t: ThreadView) {
  if (t.running) return tr("运行中")
  if (studio.isThreadUnreviewed(t)) {
    return turnStopLabel(t.lastCompletedStatus) || tr("待验收")
  }
  return formatShortTime(t.updatedAt)
}

function openGlobalSearch() {
  wsMenuOpen.value = false
  userMenuOpen.value = false
  studio.searchOpen = true
  closeRailOnMobile()
}

function toggleWsMenu() {
  wsMenuOpen.value = !wsMenuOpen.value
  userMenuOpen.value = false
  if (wsMenuOpen.value) {
    wsSearch.value = ''
    void nextTick(() => wsSearchInputEl.value?.focus({ preventScroll: true }))
  }
}

function selectFilterAll() {
  wsMenuOpen.value = false
  wsSearch.value = ''
  void studio.setRailFilterWorkspace('')
}

function selectWorkspaceFilter(id: string, e?: MouseEvent) {
  captureSwitchOrigin(e)
  wsMenuOpen.value = false
  wsSearch.value = ''
  void studio.setRailFilterWorkspace(id)
}

function openWorkspaceModal(tab: 'create' | 'mount' | 'manage') {
  wsMenuOpen.value = false
  studio.openWorkspaceModal(tab)
  closeRailOnMobile()
}

function expandMoreRecent() {
  recentLimit.value += EXPAND_STEP
}

function collapseRecent() {
  recentLimit.value = DEFAULT_RECENT_LIMIT
}

function openSettings() {
  userMenuOpen.value = false
  studio.settingsOpen = true
  closeRailOnMobile()
}

function openContacts() {
  userMenuOpen.value = false
  wsMenuOpen.value = false
  closeWorkspaceShare()
  studio.openContactsModal()
  closeRailOnMobile()
}

watch(
  () => auth.theme,
  (next, prev) => {
    if (!prev || next === prev) return
    themeFlipping.value = false
    if (themeFlipTimer) {
      clearTimeout(themeFlipTimer)
      themeFlipTimer = null
    }
    void nextTick(() => {
      if (disposed) return
      themeFlipping.value = true
      themeFlipTimer = setTimeout(() => {
        themeFlipTimer = null
        if (disposed) return
        themeFlipping.value = false
      }, 420)
    })
  },
)

function handleLogout() {
  userMenuOpen.value = false
  closeRailOnMobile()
  void auth.logout()
}

function onDocPointerDown(e: Event) {
  if (!wsMenuOpen.value && !userMenuOpen.value) return
  if (shareTargetWs.value) return
  if (railEl.value && !railEl.value.contains(e.target as Node)) {
    wsMenuOpen.value = false
    userMenuOpen.value = false
  }
}

watch(wsMenuOpen, (open) => {
  if (!open) closeWorkspaceShare()
})

watch(
  () => studio.contactsModalOpen,
  (open) => {
    if (open) {
      wsMenuOpen.value = false
      userMenuOpen.value = false
      closeWorkspaceShare()
    }
  },
)

function onDocKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    wsMenuOpen.value = false
    userMenuOpen.value = false
    if (studio.isMobile && studio.railOpen) studio.railOpen = false
  }
}

let unregisterRailOverlayCloser: (() => void) | null = null
let pointerDismissBound = false
let keyDismissBound = false

function setPointerDismiss(active: boolean) {
  if (active === pointerDismissBound || typeof document === 'undefined') return
  pointerDismissBound = active
  if (active) document.addEventListener('pointerdown', onDocPointerDown)
  else document.removeEventListener('pointerdown', onDocPointerDown)
}

function setKeyDismiss(active: boolean) {
  if (active === keyDismissBound || typeof document === 'undefined') return
  keyDismissBound = active
  if (active) document.addEventListener('keydown', onDocKeydown)
  else document.removeEventListener('keydown', onDocKeydown)
}

watch(
  () => wsMenuOpen.value || userMenuOpen.value,
  (open) => {
    setPointerDismiss(open)
  },
)

watch(
  () => wsMenuOpen.value || userMenuOpen.value || (studio.isMobile && studio.railOpen),
  (active) => {
    setKeyDismiss(active)
  },
  { immediate: true },
)

onMounted(() => {
  unregisterRailOverlayCloser = registerNativeOverlayCloser(() => {
    if (wsMenuOpen.value) {
      wsMenuOpen.value = false
      return true
    }
    if (userMenuOpen.value) {
      userMenuOpen.value = false
      return true
    }
    return false
  })
})

onBeforeUnmount(() => {
  disposed = true
  setPointerDismiss(false)
  setKeyDismiss(false)
  if (unregisterRailOverlayCloser) {
    unregisterRailOverlayCloser()
    unregisterRailOverlayCloser = null
  }
  if (themeFlipTimer) {
    clearTimeout(themeFlipTimer)
    themeFlipTimer = null
  }
})
</script>

<template>
  <aside ref="railEl" class="left-rail">
    <!-- Layer 1: Minimal Context Filter + 2 High-Frequency Actions -->
    <div class="rail-head" data-native-drag="true">
      <button
        type="button"
        class="ws-trigger"
        :class="{ open: wsMenuOpen }"
        :title="tr('按项目过滤或管理项目')"
        @click="toggleWsMenu"
      >
        <Layers v-if="isAllMode" :size="13.5" class="ws-lead-ic" />
        <Users v-else-if="isSharedThreadsFilter || isSharedWsFilter" :size="13.5" class="ws-lead-ic filtered" />
        <Folder v-else :size="13.5" class="ws-lead-ic filtered" />
        <span class="ws-name">{{ filteredWorkspaceLabel }}</span>
        <span v-if="!isAllMode && filteredWorkspaceObj?.archived" class="ws-archived-chip">{{ tr("已归档") }}</span>
        <ChevronsUpDown :size="12" class="ws-chev" />
      </button>

      <div class="rail-head-ops" data-native-no-drag="true">
        <button
          type="button"
          class="icon-btn"
          :class="{ active: studio.searchOpen }"
          :title="tr('全局搜索（{0}）', [keyLabel('search.toggle')])"
          @click="openGlobalSearch"
        >
          <Search :size="14" />
        </button>
        <button
          type="button"
          class="icon-btn rail-new-btn"
          :title="tr('新对话（{0}）', [keyLabel('thread.new')])"
          @click="onCreateDirectThread($event)"
        >
          <SquarePen :size="14" />
        </button>
        <button
          v-if="studio.isMobile"
          type="button"
          class="icon-btn"
          :title="tr('收起侧边栏')"
          @click="studio.railOpen = false"
        >
          <X :size="15" />
        </button>
      </div>

      <!-- Optional Directory Filter & Management Menu -->
      <div v-if="wsMenuOpen" class="popover-menu ws-menu">
        <div
          class="popover-item ws-opt-row ws-opt-all"
          :class="{ selected: isAllMode }"
          @click="selectFilterAll"
        >
          <Layers :size="13" class="ws-ic" />
          <span class="ws-opt-name">{{ tr("全部会话") }}</span>
          <span v-if="totalRunningCount > 0" class="status-dot running" :title="tr('{0} 个对话运行中', [totalRunningCount])" />
          <span v-if="totalUnreviewedCount > 0" class="ws-review-pill" :title="tr('{0} 个待验收', [totalUnreviewedCount])">
            {{ totalUnreviewedCount }}
          </span>
          <Check v-if="isAllMode" :size="13" class="check-ic" />
        </div>

        <div class="popover-sep" />

        <div v-if="studio.projected.workspaces.length > 5" class="ws-menu-search">
          <Search :size="12" class="ws-menu-search-ic" />
          <input
            ref="wsSearchInputEl"
            v-model="wsSearch"
            autofocus
            class="ws-menu-search-input"
            :placeholder="tr('过滤项目…')"
          />
        </div>

        <div class="ws-menu-scroll">
          <div class="popover-label ws-menu-sec-head">
            <span>{{ tr("按项目过滤 (") }}{{ filteredActiveWorkspaces.length }})</span>
          </div>

          <div
            v-for="w in filteredActiveWorkspaces"
            :key="w.id"
            class="popover-item ws-opt-row"
            :class="{ selected: studio.railFilterWorkspaceId === w.id }"
            @click="selectWorkspaceFilter(w.id, $event)"
          >
            <Folder :size="13" class="ws-ic" />
            <span class="ws-opt-name" :title="w.name">{{ w.name }}</span>
            <span
              v-if="(studio.runningCountByWorkspace[w.id] || 0) > 0"
              class="status-dot running"
              :title="tr('{0} 个对话运行中', [studio.runningCountByWorkspace[w.id]])"
            />
            <span
              v-if="(studio.unreviewedCountByWorkspace[w.id] || 0) > 0"
              class="ws-review-pill"
              :title="tr('{0} 个对话已完成待验收', [studio.unreviewedCountByWorkspace[w.id]])"
            >
              {{ studio.unreviewedCountByWorkspace[w.id] }}
            </span>
            <Check v-if="studio.railFilterWorkspaceId === w.id" :size="13" class="check-ic" />
            <button
              type="button"
              class="mini-btn ws-opt-act ws-opt-share"
              :class="{ shared: studio.ownShares.workspaces[w.id]?.isShared }"
              :disabled="!canShareWorkspace(w)"
              :title="canShareWorkspace(w) ? tr('共享项目') : shareDisabledReason(w)"
              :aria-label="tr('共享项目 {0}', [w.name])"
              @click.stop="openWorkspaceShare(w, $event)"
            >
              <Share2 :size="12.5" />
            </button>
            <button
              type="button"
              class="mini-btn ws-opt-act"
              :title="tr('归档项目（隐藏但不删除文件）')"
              @click.stop="studio.setWorkspaceArchived(w.id, true)"
            >
              <Archive :size="13" />
            </button>
          </div>

          <div v-if="!filteredActiveWorkspaces.length" class="ws-empty-mini">
            {{ wsSearch.trim() ? tr("无匹配项目") : tr("暂无项目") }}
          </div>

          <!-- Lightweight "Shared With Me" Section -->
          <template v-if="hasSharedSection">
            <div class="popover-sep" />
            <div class="popover-label ws-menu-sec-head">
              <span>{{ tr("与我共享") }}</span>
            </div>

            <div
              v-for="sw in filteredSharedWorkspaces"
              :key="sw.key || sharedWsKey(sw.ownerUserId, sw.id)"
              class="popover-item ws-opt-row ws-opt-shared"
              :class="{ selected: studio.railFilterWorkspaceId === (sw.key || sharedWsKey(sw.ownerUserId, sw.id)) }"
              @click="selectWorkspaceFilter(sw.key || sharedWsKey(sw.ownerUserId, sw.id), $event)"
            >
              <MemberAvatar :name="sw.ownerName" :username="sw.ownerUsername" :user-id="sw.ownerUserId" :size="17" />
              <span class="ws-opt-name" :title="`${sw.ownerName || sw.ownerUsername} · ${sw.name}`">{{ sw.name }}</span>
              <span
                class="ws-shared-perm-ic"
                :title="sw.sharePermission === 'collaborate' ? tr('可协作') : tr('仅查看')"
              >
                <Users v-if="sw.sharePermission === 'collaborate'" :size="11.5" />
                <Eye v-else :size="11.5" />
              </span>
              <span
                v-if="(studio.runningCountByWorkspace[sw.key || sharedWsKey(sw.ownerUserId, sw.id)] || 0) > 0"
                class="status-dot running"
              />
              <span
                v-if="(studio.unreviewedCountByWorkspace[sw.key || sharedWsKey(sw.ownerUserId, sw.id)] || 0) > 0"
                class="ws-review-pill"
              >
                {{ studio.unreviewedCountByWorkspace[sw.key || sharedWsKey(sw.ownerUserId, sw.id)] }}
              </span>
              <Check
                v-if="studio.railFilterWorkspaceId === (sw.key || sharedWsKey(sw.ownerUserId, sw.id))"
                :size="13"
                class="check-ic"
              />
            </div>

            <div
              v-if="studio.threadOnlySharedThreads.length > 0 && !wsSearch.trim()"
              class="popover-item ws-opt-row ws-opt-shared"
              :class="{ selected: isSharedThreadsFilter }"
              @click="selectWorkspaceFilter(SHARED_THREADS_FILTER_KEY, $event)"
            >
              <Users :size="13" class="ws-ic" />
              <span class="ws-opt-name">{{ tr("共享会话") }}</span>
              <span class="ws-shared-cnt mono">{{ studio.threadOnlySharedThreads.length }}</span>
              <Check v-if="isSharedThreadsFilter" :size="13" class="check-ic" />
            </div>
          </template>

          <template v-if="studio.archivedWorkspaces.length > 0">
            <div class="popover-sep" />
            <button
              type="button"
              class="ws-arch-toggle"
              @click="showArchivedInMenu = !showArchivedInMenu"
            >
              <ChevronDown v-if="archivedSectionOpen" :size="12" />
              <ChevronRight v-else :size="12" />
              <Archive :size="11.5" />
              <span>{{ tr("已归档项目 (") }}{{ filteredArchivedWorkspaces.length }})</span>
            </button>

            <div v-if="archivedSectionOpen" class="ws-arch-list">
              <div
                v-for="w in filteredArchivedWorkspaces"
                :key="w.id"
                class="popover-item ws-opt-row ws-opt-archived"
                :class="{ selected: studio.railFilterWorkspaceId === w.id }"
                @click="selectWorkspaceFilter(w.id, $event)"
              >
                <Folder :size="13" class="ws-ic muted" />
                <span class="ws-opt-name" :title="w.name">{{ w.name }}</span>
                <span
                  v-if="(studio.runningCountByWorkspace[w.id] || 0) > 0"
                  class="status-dot running"
                />
                <span
                  v-if="(studio.unreviewedCountByWorkspace[w.id] || 0) > 0"
                  class="ws-review-pill"
                >
                  {{ studio.unreviewedCountByWorkspace[w.id] }}
                </span>
                <button
                  type="button"
                  class="mini-btn ws-opt-restore"
                  :title="tr('取消归档')"
                  @click.stop="studio.setWorkspaceArchived(w.id, false)"
                >
                  <ArchiveRestore :size="13" />
                </button>
              </div>
            </div>
          </template>
        </div>

        <div class="ws-menu-footer">
          <button type="button" class="popover-item ws-foot-item" @click="openWorkspaceModal('create')">
            <FolderPlus :size="13" />
            <span>{{ tr("新建项目…") }}</span>
          </button>
          <button type="button" class="popover-item ws-foot-item" @click="openWorkspaceModal('mount')">
            <HardDrive :size="13" />
            <span>{{ tr("挂载已有目录…") }}</span>
          </button>
          <button type="button" class="popover-item ws-foot-item" @click="openWorkspaceModal('manage')">
            <Archive :size="13" />
            <span>{{ tr("项目与归档管理…") }}</span>
          </button>
        </div>
      </div>
    </div>

    <PersonalTools @open="closeRailOnMobile" />

    <!-- Layer 2: Conditional Cross-Directory Alert (ONLY when single-dir filtered & other dirs need attention) -->
    <button
      v-if="externalAttentionSummary"
      type="button"
      class="cross-ws-alert"
      :title="tr('切回「全部」查看跨目录任务')"
      @click="selectFilterAll"
    >
      <span class="cross-ws-dot" :class="{ review: externalAttentionSummary.unreviewed > 0 && externalAttentionSummary.running === 0 }" />
      <span class="cross-ws-text"> {{ tr("其他目录") }} <template v-if="externalAttentionSummary.running > 0"> · {{ externalAttentionSummary.running }} {{ tr("运行中") }}</template>
        <template v-if="externalAttentionSummary.unreviewed > 0"> · {{ externalAttentionSummary.unreviewed }} {{ tr("待验收") }}</template>
      </span>
      <span class="cross-ws-go">{{ tr("查看全部") }}</span>
    </button>

    <!-- Layer 3: Unified Flat-First Capped Session Stream -->
    <div class="rail-body">
      <nav class="thread-list">
        <!-- Attention Section (auto-surfaces ONLY when running or unreviewed tasks exist; zero duplicate rows) -->
        <template v-if="attentionThreads.length > 0">
          <div class="stream-sec-head">
            <span class="stream-sec-title">{{ tr("需要关注") }}</span>
            <span class="stream-sec-count">{{ attentionThreads.length }}</span>
            <button
              v-if="attentionUnreviewedIds.length > 0"
              type="button"
              class="review-all-btn"
              :title="tr('将当前待验收会话全部标为已验收')"
              @click="studio.markThreadsReviewed(attentionUnreviewedIds)"
            >
              <CheckCheck :size="11" />
              <span>{{ tr("全部验收") }}</span>
            </button>
          </div>

          <div
            v-for="t in attentionThreads"
            :key="t.id"
            v-memo="[
              locale,
              t,
              studio.activeThreadId === t.id,
              t.title,
              t.pinned,
              t.running,
              t.updatedAt,
              t.lastCompletedStatus,
              t.ownerUserId,
              t.ownerName,
              t.sharePermission,
              studio.ownShares.threads[t.id]?.isShared,
              studio.isThreadUnreviewed(t),
              ackingIds.has(t.id),
              archivingIds.has(t.id),
              pinTapId === t.id,
              isAllMode,
              workspaceNameOf(t.workspaceId, t),
              findAgent(t.agentId),
            ]"
            class="session-row"
            :class="{
              active: studio.activeThreadId === t.id,
              pinned: t.pinned,
              running: t.running,
              unreviewed: studio.isThreadUnreviewed(t),
              acking: ackingIds.has(t.id),
              archiving: archivingIds.has(t.id),
              'is-error': studio.isThreadUnreviewed(t) && (t.lastCompletedStatus === 'error' || t.lastCompletedStatus === 'interrupted'),
              compact: !isAllMode && !t.running && !studio.isThreadUnreviewed(t),
            }"
            role="button"
            tabindex="0"
            @click="onSelectThread(t.id, $event)"
            @keydown.enter.self.prevent="onSelectThread(t.id)"
            @keydown.space.self.prevent="onSelectThread(t.id)"
          >
            <div class="session-row-main">
              <div class="session-row-top">
                <Users v-if="t.kind === 'group'" :size="13" class="thread-ic" />
                <AgentIcon
                  v-else
                  :backend="findAgent(t.agentId)?.backend || t.agentId"
                  :name="findAgent(t.agentId)?.name || t.agentId"
                  :size="14"
                />
                <GitBranch v-if="t.parentThreadId" :size="11" class="branch-ic" :title="tr('分支对话')" />
                <span v-if="uiState.pendingThreads.has(t.id)" class="unsent">{{ tr('未发送') }}</span>
                <MemberAvatar
                  v-if="!studio.isOwnThread(t)"
                  :name="t.ownerName"
                  :username="t.ownerUsername"
                  :user-id="t.ownerUserId"
                  :size="16"
                  :title="tr('由 {0} 共享', [t.ownerName || t.ownerUsername || tr('家庭成员')])"
                />
                <span class="session-title">{{ t.title }}</span>
                <div class="thread-ops">
                  <button
                    v-if="studio.isThreadUnreviewed(t)"
                    type="button"
                    class="mini-btn review-ack"
                    :title="tr('标记已验收')"
                    @click.stop="acknowledgeThread(t.id)"
                  >
                    <Check :size="11.5" />
                  </button>
                  <template v-if="studio.isOwnThread(t)">
                    <button
                      type="button"
                      class="mini-btn"
                      :class="{ pinned: t.pinned, 'pin-tap': pinTapId === t.id }"
                      :title="t.pinned ? tr('取消置顶') : tr('置顶')"
                      @click.stop="togglePin(t.id, t.pinned)"
                    >
                      <Pin :size="11" />
                    </button>
                    <button
                      type="button"
                      class="mini-btn"
                      :title="tr('归档会话（随时可从已归档或搜索找回）')"
                      @click.stop="setThreadArchived(t.id, true, $event)"
                    >
                      <Archive :size="11" />
                    </button>
                  </template>
                </div>
              </div>

              <div class="session-row-meta">
                <span v-if="isAllMode" class="session-ws-tag">{{ workspaceNameOf(t.workspaceId, t) }}</span>
                <span v-else-if="t.kind === 'group'" class="session-ws-tag">{{ tr("多智能体群聊") }}</span>
                <span v-if="studio.isOwnThread(t) && studio.ownShares.threads[t.id]?.isShared" class="session-shared-dot" :title="tr('已共享')" />
                <span
                  v-if="t.running"
                  class="session-status running"
                >{{ tr("运行中") }}</span>
                <span
                  v-else
                  class="session-status review"
                  :class="{ err: (t.lastCompletedStatus === 'error' || t.lastCompletedStatus === 'interrupted'), cancel: t.lastCompletedStatus === 'cancelled' }"
                >
                  {{ statusLabelOf(t) }}
                </span>
              </div>
            </div>

            <div v-if="t.running" class="session-running-line" aria-hidden="true">
              <span class="session-running-band" />
            </div>
            <div
              v-else-if="studio.isThreadUnreviewed(t)"
              class="session-review-line"
              :class="{ err: (t.lastCompletedStatus === 'error' || t.lastCompletedStatus === 'interrupted') }"
              aria-hidden="true"
            />
          </div>
        </template>

        <!-- Recent Stream (capped by default to keep list calm & free of graveyard clutter) -->
        <div v-if="attentionThreads.length > 0 && visibleRecentThreads.length > 0" class="stream-sec-head recent">
          <span class="stream-sec-title">{{ tr("近期") }}</span>
        </div>

        <div
          v-for="t in visibleRecentThreads"
          :key="t.id"
          v-memo="[
            locale,
            t,
            studio.activeThreadId === t.id,
            t.title,
            t.pinned,
            t.updatedAt,
            t.ownerUserId,
            t.ownerName,
            t.sharePermission,
            studio.ownShares.threads[t.id]?.isShared,
            archivingIds.has(t.id),
            pinTapId === t.id,
            isAllMode,
            workspaceNameOf(t.workspaceId, t),
            findAgent(t.agentId),
          ]"
          class="session-row"
          :class="{
            active: studio.activeThreadId === t.id,
            pinned: t.pinned,
            compact: !isAllMode,
            archiving: archivingIds.has(t.id),
          }"
          role="button"
          tabindex="0"
          @click="onSelectThread(t.id, $event)"
          @keydown.enter.self.prevent="onSelectThread(t.id)"
          @keydown.space.self.prevent="onSelectThread(t.id)"
        >
          <div class="session-row-main">
            <div class="session-row-top">
              <Users v-if="t.kind === 'group'" :size="13" class="thread-ic" />
              <AgentIcon
                v-else
                :backend="findAgent(t.agentId)?.backend || t.agentId"
                :name="findAgent(t.agentId)?.name || t.agentId"
                :size="14"
              />
              <GitBranch v-if="t.parentThreadId" :size="11" class="branch-ic" :title="tr('分支对话')" />
              <span v-if="uiState.pendingThreads.has(t.id)" class="unsent">{{ tr('未发送') }}</span>
              <MemberAvatar
                v-if="!studio.isOwnThread(t)"
                :name="t.ownerName"
                :username="t.ownerUsername"
                :user-id="t.ownerUserId"
                :size="16"
                :title="tr('由 {0} 共享', [t.ownerName || t.ownerUsername || tr('家庭成员')])"
              />
              <span class="session-title">{{ t.title }}</span>
              <span v-if="!isAllMode && t.updatedAt" class="session-time inline-time">{{ formatShortTime(t.updatedAt) }}</span>
              <div v-if="studio.isOwnThread(t)" class="thread-ops">
                <button
                  type="button"
                  class="mini-btn"
                  :class="{ pinned: t.pinned, 'pin-tap': pinTapId === t.id }"
                  :title="t.pinned ? tr('取消置顶') : tr('置顶')"
                  @click.stop="togglePin(t.id, t.pinned)"
                >
                  <Pin :size="11" />
                </button>
                <button
                  type="button"
                  class="mini-btn"
                  :title="tr('归档会话（随时可从已归档或搜索找回）')"
                  @click.stop="setThreadArchived(t.id, true, $event)"
                >
                  <Archive :size="11" />
                </button>
              </div>
            </div>

            <div v-if="isAllMode" class="session-row-meta">
              <span class="session-ws-tag">{{ workspaceNameOf(t.workspaceId, t) }}</span>
              <span v-if="studio.isOwnThread(t) && studio.ownShares.threads[t.id]?.isShared" class="session-shared-dot" :title="tr('已共享')" />
              <span v-if="t.updatedAt" class="session-time">{{ formatShortTime(t.updatedAt) }}</span>
            </div>
          </div>
        </div>

        <!-- Stream Cap Controls (only when older sessions exist beyond cap) -->
        <div v-if="hiddenRecentCount > 0 || recentLimit > DEFAULT_RECENT_LIMIT" class="stream-cap-row">
          <button
            v-if="hiddenRecentCount > 0"
            type="button"
            class="stream-cap-btn"
            @click="expandMoreRecent"
          > {{ tr("展开更多 · 还有") }} {{ hiddenRecentCount }} {{ tr("条") }} </button>
          <button
            v-if="recentLimit > DEFAULT_RECENT_LIMIT"
            type="button"
            class="stream-cap-btn quiet"
            @click="collapseRecent"
          > {{ tr("收起") }} </button>
        </div>

        <div v-if="!attentionThreads.length && !visibleRecentThreads.length" class="empty-threads"> {{ tr("暂无活跃会话") }} </div>

        <!-- Collapsible Archived Sessions -->
        <template v-if="scopedArchivedThreads.length > 0">
          <button
            type="button"
            class="thread-arch-toggle"
            :title="tr('超过 {0} 天未活跃的会话会自动归档', [studio.threadAutoArchiveDays])"
            @click="showArchivedThreads = !showArchivedThreads"
          >
            <ChevronDown v-if="archivedThreadsOpen" :size="12" />
            <ChevronRight v-else :size="12" />
            <Archive :size="11.5" />
            <span>{{ tr("已归档 (") }}{{ scopedArchivedThreads.length }})</span>
          </button>

          <div v-if="archivedThreadsOpen" class="archived-thread-group">
            <div
              v-for="t in scopedArchivedThreads"
              :key="t.id"
              v-memo="[
                locale,
                t,
                studio.activeThreadId === t.id,
                t.title,
                t.updatedAt,
                confirmDeleteId === t.id,
                findAgent(t.agentId),
              ]"
              class="session-row archived-row compact"
              :class="{ active: studio.activeThreadId === t.id, 'confirming-del': confirmDeleteId === t.id }"
              role="button"
              tabindex="0"
              @click="onSelectThread(t.id, $event)"
              @keydown.enter.self.prevent="onSelectThread(t.id)"
              @keydown.space.self.prevent="onSelectThread(t.id)"
              @mouseleave="confirmDeleteId === t.id && clearConfirmDelete()"
            >
              <div class="session-row-main">
                <div class="session-row-top">
                  <Users v-if="t.kind === 'group'" :size="13" class="thread-ic" />
                  <AgentIcon
                    v-else
                    :backend="findAgent(t.agentId)?.backend || t.agentId"
                    :name="findAgent(t.agentId)?.name || t.agentId"
                    :size="14"
                  />
                  <span v-if="uiState.pendingThreads.has(t.id)" class="unsent">{{ tr('未发送') }}</span>
              <span class="session-title">{{ t.title }}</span>
                  <span v-if="t.updatedAt" class="session-time inline-time">{{ formatShortTime(t.updatedAt) }}</span>
                  <MemberAvatar v-if="!studio.isOwnThread(t)" :name="t.ownerName" :username="t.ownerUsername" :user-id="t.ownerUserId" :size="16" />
                  <div v-else-if="t.archived" class="thread-ops">
                    <button
                      type="button"
                      class="mini-btn restore"
                      :title="tr('取消归档')"
                      @click.stop="setThreadArchived(t.id, false)"
                    >
                      <ArchiveRestore :size="11.5" />
                    </button>
                    <button
                      type="button"
                      class="mini-btn del"
                      :class="{ confirming: confirmDeleteId === t.id }"
                      :title="confirmDeleteId === t.id ? tr('再次点击将永久删除此会话') : tr('彻底删除')"
                      @click.stop="onClickArchivedDelete(t.id, $event)"
                    >
                      <Trash2 :size="11" />
                      <span v-if="confirmDeleteId === t.id" class="del-confirm-txt">{{ tr("确认删") }}</span>
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </template>
      </nav>

      <!-- Layer 4: Minimal Borderless Utility Footer -->
      <div class="rail-footer">
        <div class="rail-glass-bottom" aria-hidden="true">
          <span class="veil-tint" />
        </div>

        <div v-if="userMenuOpen" class="popover-menu user-menu">
          <UserMenuUsage />
          <div class="popover-sep" />
          <button type="button" class="popover-item user-contacts-item" @click="openContacts">
            <Users :size="13" />
            <span class="user-contacts-label">{{ tr("联系人") }}</span>
            <span v-if="studio.pendingContactCount > 0" class="user-contacts-badge mono">
              {{ studio.pendingContactCount }}
            </span>
          </button>
          <button type="button" class="popover-item danger" @click="handleLogout">
            <LogOut :size="13" />
            <span>{{ tr("退出登录") }}</span>
          </button>
        </div>

        <div class="rail-foot-bar">
          <button
            type="button"
            class="user-trigger"
            :class="{ open: userMenuOpen }"
            :title="studio.pendingContactCount > 0 ? tr('有 {0} 条联系人申请待处理', [studio.pendingContactCount]) : tr('账号与用量')"
            @click="userMenuOpen = !userMenuOpen; wsMenuOpen = false"
          >
            <span class="avatar-wrap">
              <span class="avatar">{{ (auth.user?.displayName || auth.user?.username || 'U').slice(0, 1).toUpperCase() }}</span>
              <span
                v-if="studio.pendingContactCount > 0"
                class="user-pending-dot"
                aria-hidden="true"
              />
            </span>
            <span class="user-name">{{ auth.user?.displayName || auth.user?.username }}</span>
            <ChevronsUpDown :size="11" class="ws-chev" />
          </button>

          <div class="rail-foot-ops">
            <button
              type="button"
              class="icon-btn"
              :title="auth.theme === 'dark' ? tr('切换浅色外观') : tr('切换深色外观')"
              @click="auth.toggleTheme"
            >
              <Sun v-if="auth.theme === 'dark'" :size="14" :class="{ 'theme-flip': themeFlipping }" />
              <Moon v-else :size="14" :class="{ 'theme-flip': themeFlipping }" />
            </button>
            <button
              type="button"
              class="icon-btn"
              :title="tr('工作台设置与诊断')"
              @click="openSettings"
            >
              <Settings :size="14" />
            </button>
          </div>
        </div>
      </div>
    </div>

    <SharePopover
      v-if="shareTargetWs"
      target-type="workspace"
      :target-id="shareTargetWs.id"
      :title="shareTargetWs.name"
      :anchor-el="shareTargetAnchorEl"
      @close="closeWorkspaceShare"
    />
  </aside>
</template>

<style scoped>
.unsent { color: var(--accent-color); font-size: var(--ui-font-meta); white-space: nowrap; }
.left-rail {
  width: var(--rail-width);
  flex-shrink: 0;
  height: 100%;
  display: flex;
  flex-direction: column;
  /* Zero desktop backdrop-filter (saves ~950k Retina px/frame over smooth ambient gradient) */
  background: var(--glass-rail-bg);
  border-right: 1px solid color-mix(in srgb, var(--glass-border) 58%, transparent);
  box-shadow: none;
  position: relative;
  z-index: 4;
}

.rail-head {
  position: relative;
  height: var(--topbar-height);
  padding: 0 8px 0 10px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  background: transparent;
  border-bottom: none;
  box-shadow: none;
  flex-shrink: 0;
  z-index: 12;
}

.ws-trigger {
  flex: 1;
  min-width: 0;
  height: var(--ui-control-h);
  padding: 0 9px;
  border-radius: var(--radius-sm);
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: var(--ui-font-title);
  font-weight: 600;
  letter-spacing: -0.012em;
  background: transparent;
  border: 1px solid transparent;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: none;
  transition: background 140ms var(--ease-out);
}
.ws-trigger:hover,
.ws-trigger:active,
.ws-trigger.open {
  background: color-mix(in srgb, var(--glass-tint) 30%, transparent);
}
.ws-lead-ic {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
}
.ws-lead-ic.filtered {
  color: var(--accent-color);
}
.ws-name {
  flex: 1;
  text-align: left;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ws-chev {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
}
.ws-archived-chip {
  font-size: var(--ui-font-meta);
  padding: 2px 7px;
  border-radius: 99px;
  background: var(--warn-soft);
  color: var(--warn);
  flex-shrink: 0;
}
.rail-head-ops {
  display: flex;
  align-items: center;
  gap: 2px;
}
.rail-new-btn {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.rail-new-btn:hover {
  color: var(--accent-color) !important;
}

/* Directory Filter Popover */
.ws-menu {
  position: absolute;
  top: calc(100% + 2px);
  left: 10px;
  right: 10px;
  max-height: min(74dvh, 520px);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  /* Keep the glass backdrop aligned from the opening frame. */
  animation: none;
}
.ws-opt-all {
  font-weight: 600;
}
.ws-menu-search {
  display: flex;
  align-items: center;
  flex-shrink: 0;
  gap: 8px;
  height: var(--ui-control-h);
  padding: 0 10px;
  margin: 2px 3px 6px;
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--glass-border-strong) 62%, transparent);
  background: color-mix(in srgb, var(--glass-tint) 32%, transparent);
  box-shadow: inset 0 1px 1.5px rgba(15, 23, 42, 0.04);
}
.ws-menu-search:focus-within {
  border-color: color-mix(in srgb, var(--accent-color) 32%, var(--glass-border-strong));
}
.ws-menu-search-ic {
  color: color-mix(in srgb, var(--vibrancy-text-secondary, var(--ink-secondary)) 72%, var(--vibrancy-text-muted, var(--ink-muted)));
  flex-shrink: 0;
}
.ws-menu-search:focus-within .ws-menu-search-ic {
  color: var(--accent-color);
}
.ws-menu-search-input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  padding: 0;
  font-size: var(--ui-font-control);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-menu-search-input::placeholder {
  color: color-mix(in srgb, var(--vibrancy-text-secondary, var(--ink-secondary)) 68%, var(--vibrancy-text-muted, var(--ink-muted)));
  opacity: 1;
}
.ws-menu-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding-bottom: 10px;
  -webkit-mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 10px), transparent 100%);
  mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 10px), transparent 100%);
}
.ws-menu-sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.ws-opt-row {
  position: relative;
  gap: 7px;
  padding-right: 6px;
  cursor: pointer;
}
.ws-opt-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ws-opt-act {
  opacity: 0;
  flex-shrink: 0;
  transition: opacity 120ms ease, color 120ms ease, background 120ms ease;
}
.ws-opt-row:hover .ws-opt-act,
.ws-opt-row:focus-within .ws-opt-act {
  opacity: 1;
}
.ws-opt-share.shared {
  opacity: 1;
  color: var(--accent-color);
}
.ws-opt-share:disabled {
  opacity: 0.25;
}
.ws-shared-perm-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}
.ws-shared-cnt {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.session-shared-dot {
  width: 5.5px;
  height: 5.5px;
  border-radius: 50%;
  background: var(--accent-color);
  flex-shrink: 0;
}
.ws-opt-restore {
  flex-shrink: 0;
  color: var(--accent-color);
}
.ws-opt-archived {
  opacity: 0.78;
}
.ws-opt-archived:hover {
  opacity: 1;
}
.ws-empty-mini {
  padding: 10px;
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  text-align: center;
}
.ws-arch-toggle {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  min-height: var(--ui-control-h-sm);
  padding: 6px 10px;
  border-radius: var(--radius-xs);
  font-size: var(--ui-font-sub);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: background 120ms ease, color 120ms ease;
}
.ws-arch-toggle:hover {
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-arch-list {
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding-left: 4px;
}
.ws-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ws-ic.muted {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.check-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ws-review-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: calc(20px * var(--ui-scale));
  height: calc(20px * var(--ui-scale));
  padding: 0 6px;
  border-radius: 99px;
  font-size: var(--ui-font-meta);
  font-weight: 700;
  color: #ffffff;
  background: var(--success-solid);
  box-shadow: 0 1px 3px color-mix(in srgb, var(--success-solid) 32%, transparent);
  flex-shrink: 0;
}
.ws-menu-footer {
  border-top: 1px solid color-mix(in srgb, var(--vibrancy-text-muted, var(--ink-muted)) 20%, var(--glass-border));
  margin-top: 2px;
  padding-top: 4px;
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
  gap: 1px;
}
.ws-foot-item {
  font-size: var(--ui-font-menu);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.ws-foot-item:hover {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

/* Conditional Cross-Directory Alert (1-line quiet strip, 0 height in All mode) */
.cross-ws-alert {
  margin: 2px 10px 4px;
  padding: 8px 10px;
  border-radius: 9px;
  display: flex;
  align-items: center;
  gap: 7px;
  background: color-mix(in srgb, var(--accent-color) 9%, transparent);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-size: var(--ui-font-sub);
  text-align: left;
  flex-shrink: 0;
  transition: background 140ms ease, color 140ms ease;
}
.cross-ws-alert:hover {
  background: color-mix(in srgb, var(--accent-color) 15%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.cross-ws-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--running-head);
  flex-shrink: 0;
}
.cross-ws-dot.review {
  background: var(--success);
}
.cross-ws-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cross-ws-go {
  color: var(--accent-color);
  font-weight: 500;
  flex-shrink: 0;
}

/* Scrollable Flat-First Session Stream */
.rail-body {
  flex: 1;
  min-height: 0;
  position: relative;
  display: flex;
  flex-direction: column;
}

.thread-list {
  flex: 1;
  height: 100%;
  overflow-y: auto;
  padding: 4px 8px calc(76px * var(--ui-scale));
  display: flex;
  flex-direction: column;
  gap: 3px;
  -webkit-mask-image: linear-gradient(
    to bottom,
    transparent 0px,
    rgba(0, 0, 0, 0.72) 5px,
    #000 12px,
    #000 calc(100% - 62px),
    rgba(0, 0, 0, 0.28) calc(100% - 38px),
    transparent calc(100% - 12px)
  );
  mask-image: linear-gradient(
    to bottom,
    transparent 0px,
    rgba(0, 0, 0, 0.72) 5px,
    #000 12px,
    #000 calc(100% - 62px),
    rgba(0, 0, 0, 0.28) calc(100% - 38px),
    transparent calc(100% - 12px)
  );
}

.stream-sec-head {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 9px 4px;
  font-size: var(--ui-font-meta);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  letter-spacing: 0.01em;
}
.stream-sec-head.recent {
  margin-top: 8px;
}
.stream-sec-count {
  font-weight: 500;
  opacity: 0.85;
}
.review-all-btn {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: calc(28px * var(--ui-scale));
  padding: 3px 8px;
  border-radius: 7px;
  font-size: var(--ui-font-sub);
  font-weight: 500;
  color: var(--success);
  background: transparent;
  transition: background 120ms ease, color 120ms ease;
}
.review-all-btn:hover {
  background: color-mix(in srgb, var(--success) 13%, transparent);
}

/* Calm Highlight-Free Session Rows */
.session-row {
  position: relative;
  display: flex;
  align-items: stretch;
  cursor: pointer;
  border-radius: 9px;
  background-color: transparent;
  background-image: none;
  border: 1px solid transparent;
  box-shadow: none;
  overflow: hidden;
  flex-shrink: 0;
  transition: background-color 140ms ease, opacity 180ms ease;
}
.session-row:active,
.session-row[data-pressed='true'] {
  background-color: var(--touch-press-wash);
  transition-duration: 70ms;
}
.session-row.acking {
  background-color: color-mix(in srgb, var(--success) 22%, transparent) !important;
  opacity: 0.25;
  transform: translateX(8px) scale(0.985);
}
.session-row.archiving {
  opacity: 0.16;
  transform: translateY(4px) scale(0.975);
  pointer-events: none;
}
.session-row:not(.active):hover {
  background-color: color-mix(in srgb, var(--glass-tint) 24%, transparent);
}

/* Active Row: serene flat tint + crisp left accent anchor (zero 135deg sheen, zero white border) */
.session-row.active {
  background-color: color-mix(in srgb, var(--accent-color) 10%, color-mix(in srgb, var(--glass-tint) 28%, transparent));
  background-image: none;
  border-color: transparent;
  box-shadow: inset 2.5px 0 0 var(--accent-color);
}

/* Unreviewed Row: subtle status tint + left accent without loud white borders */
.session-row.unreviewed:not(.active) {
  background-color: color-mix(in srgb, var(--success) 7.5%, transparent);
  box-shadow: inset 2.5px 0 0 var(--success);
}
.session-row.unreviewed:not(.active):hover {
  background-color: color-mix(in srgb, var(--success) 12%, transparent);
}
.session-row.unreviewed.is-error:not(.active) {
  background-color: color-mix(in srgb, var(--danger) 7.5%, transparent);
  box-shadow: inset 2.5px 0 0 var(--danger);
}

/* Top-right pinned corner dot */
.session-row.pinned::after {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  width: 9px;
  height: 9px;
  background: var(--accent-color);
  opacity: 0.72;
  clip-path: polygon(0 0, 100% 0, 100% 100%);
  pointer-events: none;
  z-index: 2;
}

.session-row-main {
  flex: 1;
  min-width: 0;
  padding: 6.5px 8px 6.5px 10px;
  display: flex;
  flex-direction: column;
  gap: 2.5px;
}
.session-row.compact .session-row-main {
  padding: 7px 8px 7px 10px;
}

.session-row-top {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.thread-ic,
.branch-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.session-title {
  flex: 1;
  min-width: 0;
  font-size: var(--ui-font-menu);
  font-weight: 480;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.session-row.active .session-title,
.session-row.unreviewed .session-title {
  font-weight: 600;
}

.session-row-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  padding-left: 20px;
  min-width: 0;
}
.session-ws-tag {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.9;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.session-time {
  margin-left: auto;
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.85;
  white-space: nowrap;
  flex-shrink: 0;
}
.session-row:hover .inline-time {
  display: none;
}

.session-status {
  margin-left: auto;
  font-size: var(--ui-font-meta);
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
}
.session-status.running {
  color: var(--running-head);
}
.session-status.review {
  color: var(--success);
}
.session-status.review.err {
  color: var(--danger);
}
.session-status.review.cancel {
  color: var(--running-head);
}

.session-review-line {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: 1.5px;
  background: linear-gradient(90deg, var(--success) 0%, color-mix(in srgb, var(--success) 35%, transparent) 68%, transparent 100%);
  pointer-events: none;
  z-index: 2;
}
.session-review-line.err {
  background: linear-gradient(90deg, var(--danger) 0%, color-mix(in srgb, var(--danger) 35%, transparent) 68%, transparent 100%);
}

/* Bottom-edge travelling amber comet for running sessions */
.session-running-line {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: 1.5px;
  overflow: hidden;
  pointer-events: none;
  z-index: 2;
}
.session-running-line::before {
  content: '';
  position: absolute;
  inset: 0;
  background: var(--running-track);
}
.session-running-band {
  display: block;
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  width: 38%;
  background: linear-gradient(90deg, transparent, var(--running-comet) 72%, var(--running-head));
  animation: cometSweep 1.65s linear infinite;
}
@keyframes cometSweep {
  0% { transform: translateX(-110%); }
  100% { transform: translateX(275%); }
}

.thread-ops {
  display: none;
  gap: 1px;
  flex-shrink: 0;
}
.session-row:hover .thread-ops,
.session-row:focus-within .thread-ops,
.session-row.confirming-del .thread-ops {
  display: flex;
}
.mini-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: calc(28px * var(--ui-scale));
  height: calc(28px * var(--ui-scale));
  padding: 4px;
  border-radius: 6px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: background 120ms ease, color 120ms ease, filter 140ms ease;
}
.mini-btn > svg.lucide {
  width: calc(14px * var(--ui-scale));
  height: calc(14px * var(--ui-scale));
}
.mini-btn:active {
  filter: brightness(1.07);
  color: var(--accent-color);
  transition-duration: 85ms;
}
.mini-btn.pin-tap {
  color: var(--accent-color);
}
.theme-flip {
  animation: themeCrossfade 380ms var(--ease-tactile, cubic-bezier(0.22, 1, 0.36, 1));
}
@keyframes themeCrossfade {
  0% {
    opacity: 0.35;
    transform: rotate(-28deg) scale(0.86);
  }
  100% {
    opacity: 1;
    transform: rotate(0deg) scale(1);
  }
}
.mini-btn:hover {
  background: var(--bg-hover);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.mini-btn.pinned,
.mini-btn.restore:hover {
  color: var(--accent-color);
}
.mini-btn.review-ack:hover {
  color: var(--success);
}
.mini-btn.del:hover {
  color: var(--danger);
}
.mini-btn.del.confirming {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 6px;
  color: var(--danger);
  background: var(--danger-soft);
  border-radius: var(--radius-pill);
}
.del-confirm-txt {
  font-size: var(--ui-font-meta);
  font-weight: 600;
  line-height: 1;
  white-space: nowrap;
}

/* Stream Cap Control */
.stream-cap-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 6px 3px;
  margin-top: 2px;
}
.stream-cap-btn {
  font-size: var(--ui-font-sub);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  min-height: var(--ui-control-h-sm);
  padding: 4px 10px;
  border-radius: 7px;
  transition: background 120ms ease, color 120ms ease;
}
.stream-cap-btn:hover {
  background: color-mix(in srgb, var(--glass-tint) 24%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.stream-cap-btn.quiet {
  margin-left: auto;
  opacity: 0.85;
}

.empty-threads {
  padding: 28px 8px;
  text-align: center;
  font-size: var(--ui-font-control);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.thread-arch-toggle {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  min-height: var(--ui-control-h-sm);
  margin-top: 6px;
  padding: 6px 9px;
  border-radius: 8px;
  font-size: var(--ui-font-sub);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.92;
  transition: background 120ms ease, color 120ms ease, opacity 120ms ease;
}
.thread-arch-toggle:hover {
  background: color-mix(in srgb, var(--glass-tint) 24%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  opacity: 1;
}
.archived-thread-group {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin-top: 2px;
}
.session-row.archived-row {
  opacity: 0.72;
}
.session-row.archived-row:hover,
.session-row.archived-row.active {
  opacity: 1;
}

/* Minimal Borderless Footer */
.rail-footer {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  z-index: 8;
  padding: 6px 8px 8px 10px;
  border-top: none;
  background: transparent;
  pointer-events: none;
}
.rail-footer > *:not(.rail-glass-bottom) {
  position: relative;
  z-index: 2;
  pointer-events: auto;
}
.rail-glass-bottom {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  top: -12px;
  z-index: 1;
  pointer-events: none;
  overflow: hidden;
}
.rail-glass-bottom .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
  background: var(--glass-edge-bottom-tint);
  -webkit-mask-image: linear-gradient(to top, #000 0%, #000 52%, rgba(0, 0, 0, 0.32) 80%, transparent 100%);
  mask-image: linear-gradient(to top, #000 0%, #000 52%, rgba(0, 0, 0, 0.32) 80%, transparent 100%);
}
.rail-foot-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}
.rail-foot-ops {
  display: flex;
  align-items: center;
  gap: 2px;
  flex-shrink: 0;
}
.user-trigger {
  flex: 1;
  min-width: 0;
  height: var(--ui-control-h);
  padding: 0 8px 0 6px;
  border-radius: var(--radius-sm);
  display: inline-flex;
  align-items: center;
  gap: 8px;
  background: transparent;
  border: 1px solid transparent;
  box-shadow: none;
  transition: background 140ms var(--ease-out), filter 150ms var(--ease-out);
}
.user-trigger:active {
  filter: brightness(1.06);
  transition-duration: 85ms;
}
.user-trigger:hover,
.user-trigger.open {
  background: color-mix(in srgb, var(--glass-tint) 30%, transparent);
}
.avatar-wrap {
  position: relative;
  display: inline-flex;
  flex-shrink: 0;
}
.avatar {
  width: calc(26px * var(--ui-scale));
  height: calc(26px * var(--ui-scale));
  border-radius: 50%;
  background: linear-gradient(135deg, color-mix(in srgb, var(--accent-solid) 82%, #fff), var(--accent-solid));
  color: #ffffff;
  font-size: var(--ui-font-meta);
  font-weight: 600;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.user-pending-dot {
  position: absolute;
  top: -1px;
  right: -1px;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--accent-solid);
  box-shadow: 0 0 0 1.5px var(--glass-rail-bg, var(--bg-surface));
}
.user-contacts-label {
  flex: 1;
  text-align: left;
}
.user-contacts-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: calc(18px * var(--ui-scale));
  height: calc(18px * var(--ui-scale));
  padding: 0 5px;
  border-radius: 999px;
  font-size: var(--ui-font-meta);
  font-weight: 700;
  color: #ffffff;
  background: var(--accent-solid);
  flex-shrink: 0;
}
.user-name {
  flex: 1;
  text-align: left;
  font-size: var(--ui-font-control);
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.user-menu {
  position: absolute;
  bottom: calc(100% + 6px);
  left: 10px;
  right: 10px;
}
.user-usage-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 7px 10px;
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

@media (max-width: 768px) {
  .left-rail {
    position: fixed;
    top: 0;
    bottom: 0;
    left: 0;
    width: min(88vw, calc(316px * var(--ui-scale)));
    height: 100%;
    z-index: 50;
    padding-left: var(--safe-left);
    background: transparent;
    box-shadow: var(--glass-shadow-lg);
  }
  /* Render mobile drawer backdrop blur on a sibling pseudo-layer rather than on .left-rail
     itself so nested .ws-menu / .user-menu popovers stay outside its backdrop root and
     genuinely refract & blur the conversation list behind them. */
  .left-rail::before {
    content: '';
    position: absolute;
    inset: 0;
    z-index: -1;
    pointer-events: none;
    background: var(--glass-rail-bg);
    backdrop-filter: var(--glass-blur-md);
    -webkit-backdrop-filter: var(--glass-blur-md);
  }
  .rail-head {
    height: calc(var(--topbar-height) + var(--safe-top));
    padding-top: var(--safe-top);
  }
  .ws-trigger,
  .user-trigger {
    height: var(--ui-control-h);
    font-size: var(--ui-font-title);
  }
  .thread-list {
    -webkit-overflow-scrolling: touch;
    overscroll-behavior: contain;
    padding-bottom: calc(80px * var(--ui-scale) + var(--safe-bottom));
    gap: 4px;
  }
  .session-row-main {
    padding: 10px 10px 10px 12px;
  }
  .session-title {
    font-size: var(--ui-font-menu);
  }
  .rail-footer {
    padding-bottom: max(10px, var(--safe-bottom));
  }
}

@media (hover: none), (max-width: 768px) {
  .ws-menu .popover-item,
  .ws-arch-toggle {
    min-height: var(--ui-menu-item-h);
  }
  .thread-ops {
    display: flex;
    opacity: 0.78;
  }
  .inline-time {
    display: none;
  }
  .ws-opt-act {
    opacity: 0.82;
  }
  .mini-btn {
    min-width: calc(32px * var(--ui-scale));
    height: calc(32px * var(--ui-scale));
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }
}
</style>
