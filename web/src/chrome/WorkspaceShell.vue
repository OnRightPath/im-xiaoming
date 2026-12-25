<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, watch } from 'vue'
import { Loader2, MessageSquare, ShieldAlert } from 'lucide-vue-next'
import { useScratchStore } from '@/stores/scratchStore'
import { useBtwStore } from '@/stores/btwStore'
import { useCanvasDrafts } from '@/stores/canvasDrafts'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { useUiStore } from '@/stores/uiStore'
import { useAuthStore } from '@/stores/auth'
import {
  dismissStaleAssetsNotice,
  registerBeforeAssetReload,
  registerDirtyGuard,
  reloadForAssetUpdate,
  savePendingReloadTarget,
  staleAssetsDetected,
} from '@/utils/assetRecovery'
import { closeRegisteredOverlay, registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { useShortcutPreferences } from '@/shortcuts/preferences'
import { executeCommand, onGlobalKeydown as dispatchGlobalKeydown, registerCommand } from '@/shortcuts/registry'
import type { CommandId } from '@/shortcuts/bindings'
import { dispatchCommand } from '@/kernel/protocol'
import TaskReview from '@/learning/TaskReview.vue'
import ScheduleStage from '@/stages/ScheduleStage.vue'
import ScratchStage from '@/stages/ScratchStage.vue'
import { discard } from '@/learning/episode'
import AgendaNotice from './AgendaNotice.vue'
import ShareNoticeToast from './ShareNoticeToast.vue'
import BtwFloatingCard from '@/thread/BtwFloatingCard.vue'
import FocusThread from '@/thread/FocusThread.vue'
import ChatSelectionBar from './ChatSelectionBar.vue'
import LeftRail from './LeftRail.vue'
import TopBar from './TopBar.vue'

const ContactsModal = defineAsyncComponent(() => import('@/modals/ContactsModal.vue'))
const CreateGroupModal = defineAsyncComponent(() => import('@/modals/CreateGroupModal.vue'))
const SearchPaletteModal = defineAsyncComponent(() => import('@/modals/SearchPaletteModal.vue'))
const SettingsModal = defineAsyncComponent(() => import('@/modals/SettingsModal.vue'))
const WorkspaceManagerModal = defineAsyncComponent(() => import('@/modals/WorkspaceManagerModal.vue'))
const WhiteboardStage = defineAsyncComponent(() => import('@/stages/WhiteboardStage.vue'))
const SurfaceHost = defineAsyncComponent(() => import('@/surfaces/SurfaceHost.vue'))

defineProps<{
  entering?: boolean
}>()

const studio = useStudioStore()
const auth = useAuthStore()
const btw = useBtwStore()
// The canvas can be unmounted while the user switches workspaces (including shared vs owned ws-default).
watch([() => studio.activeWorkspaceKey, () => studio.activeWorkspace?.id], ([, id]) => {
  if (studio.fileOpenRequest?.workspaceId !== id) {
    studio.fileOpenRequest = null
    studio.activeFilePath = ''
  }
  if (studio.activeSnapshot?.workspaceId !== id) studio.activeSnapshot = null
}, { flush: 'sync' })

watch(() => studio.settingsOpen, (open) => {
  if (!open) studio.settingsAgentAuthId = ''
})
const ui = useUiStore()
const stage = useStageStore()
const scratch = useScratchStore()
const canvasDrafts = useCanvasDrafts()
const unregisterShellDirtyGuard = registerDirtyGuard(() =>
  canvasDrafts.drafts.size > 0 || canvasDrafts.pendingWrites.size > 0 || Boolean(scratch.composerDraft.trim()),
)
const unregisterBeforeReload = registerBeforeAssetReload(() => {
  const userId = auth.user?.id
  if (userId === undefined) return
  if (stage.activeSpoke === 'canvas' && stage.canvasLens === 'files' && studio.activeFilePath) {
    savePendingReloadTarget({
      userId,
      workspaceId: studio.activeWorkspace?.id,
      path: studio.activeFilePath,
    })
  } else if (stage.activeSpoke === 'schedule' || stage.activeSpoke === 'whiteboard' || stage.activeSpoke === 'scratch') {
    savePendingReloadTarget({
      userId,
      workspaceId: studio.activeWorkspace?.id,
      spoke: stage.activeSpoke,
    })
  }
})
watch(() => studio.activeWorkspaceId, id => {
  if (stage.taskSession && stage.taskSession.workspaceId !== id) {
    discard(stage.taskSession)
    stage.taskSession = null
  }
}, { flush: 'sync' })
let unregisterOverlayCloser: (() => void) | null = null
const stopShortcutPrefs = useShortcutPreferences(() => auth.user?.username)
let lastThreadId = ''
watch(() => studio.activeThreadId, (next, previous) => {
  if (previous && previous !== next) lastThreadId = previous
})

const collapsedRailTitle = computed(() => {
  if (!stage.spokeOpen || stage.companionOpen) return ''
  if (stage.pendingApprovalCount > 0) {
    return tr("有 {0} 项待审批或待确认提问（点击展开对话）", [stage.pendingApprovalCount])
  }
  if (studio.activeThread?.running) {
    const pulse = studio.activeThreadPulse
    const parts = [pulse.detail, pulse.progress].filter(Boolean)
    return parts.length ? tr("{0}（点击展开对话）", [parts.join(' · ')]) : tr("对话运行中（点击展开对话）")
  }
  return tr("展开主角对话副驾")
})

async function focusNextPending() {
  if (stage.spokeOpen && !stage.companionOpen) stage.toggleCompanion()
  await nextTick()
  const pending = [...document.querySelectorAll<HTMLElement>('[data-shortcut-pending]')]
    .filter(el => el.getClientRects().length > 0)
  if (!pending.length) return
  const current = pending.indexOf(document.activeElement as HTMLElement)
  const next = pending[(current + 1) % pending.length]
  next.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
  next.focus({ preventScroll: true })
}

function navigateThread(offset: number) {
  const threads = studio.allActiveThreads
  if (!threads.length) return
  const current = threads.findIndex(thread => thread.id === studio.activeThreadId)
  const index = current < 0
    ? (offset > 0 ? 0 : threads.length - 1)
    : (current + offset + threads.length) % threads.length
  const target = threads[index]
  if (target) void studio.jumpToThread(target.id)
}

const globalCommandHandlers: Partial<Record<CommandId, () => unknown>> = {
  'search.toggle': () => { studio.searchOpen = !studio.searchOpen },
  'composer.focus': async () => {
    if (stage.spokeOpen && !stage.companionOpen) stage.toggleCompanion()
    await nextTick()
    if (studio.isActiveThreadReadOnly) {
      document.querySelector<HTMLButtonElement>('.ro-fork-btn')?.focus({ preventScroll: true })
    } else {
      document.querySelector<HTMLTextAreaElement>('.composer-input')?.focus({ preventScroll: true })
    }
  },
  'thread.btw': () => { btw.open() },
  'thread.new': () => { void studio.createThread({ kind: 'direct' }) },
  'thread.previous': () => navigateThread(-1),
  'thread.next': () => navigateThread(1),
  'thread.last': () => { if (lastThreadId) void studio.jumpToThread(lastThreadId) },
  'thread.pending': () => focusNextPending(),
  'thread.stop': () => {
    const threadId = studio.activeThreadId
    if (threadId && studio.activeThread?.running && !studio.isActiveThreadReadOnly) {
      void dispatchCommand('thread.cancel', {
        ...(studio.activeOwnerUserId ? { ownerUserId: studio.activeOwnerUserId } : {}),
        threadId,
      })
    }
  },
  'rail.toggle': () => { studio.railOpen = !studio.railOpen },
  'canvas.files': () => studio.openCanvas('files'),
  'canvas.terminal': () => {
    if (!studio.canOpenTerminal) {
      studio.setError(tr('仅查看权限不支持打开终端'))
      return
    }
    studio.openCanvas('terminal')
  },
  'canvas.diff': () => studio.openCanvas('diff'),
  'canvas.monitor': () => studio.openCanvas('monitor'),
  'scratch.toggle': () => stage.toggleScratch(),
  'schedule.toggle': () => stage.toggleSchedule(),
  'workspace.manage': () => studio.openWorkspaceModal('manage'),
  'group.create': () => { studio.createGroupOpen = true },
  'settings.open': () => { studio.settingsOpen = true },
  'settings.shortcuts': () => { ui.settingsSection = 'shortcuts'; studio.settingsOpen = true },
}
const unregisterCommands = Object.entries(globalCommandHandlers).map(([id, run]) =>
  registerCommand(id as CommandId, run!),
)
function handleShortcut(id: CommandId) {
  executeCommand(id)
}
function onGlobalKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && e.target instanceof Element && e.target.closest('.shortcut-key.recording')) return
  dispatchGlobalKeydown(e, handleShortcut, closeRegisteredOverlay)
}

onMounted(() => {
  void studio.boot()
  window.addEventListener('keydown', onGlobalKeydown, true)
  unregisterOverlayCloser = registerNativeOverlayCloser(() => ui.closeTopOverlay())
})

onBeforeUnmount(() => {
  unregisterShellDirtyGuard()
  unregisterBeforeReload()
  window.removeEventListener('keydown', onGlobalKeydown, true)
  stopShortcutPrefs()
  unregisterCommands.forEach(unregister => unregister())
  unregisterOverlayCloser?.()
  unregisterOverlayCloser = null
  studio.shutdown()
})
</script>

<template>
  <div
    class="studio-root"
    :class="{ 'rail-collapsed': !studio.railOpen, 'is-entering': Boolean(entering) }"
    @pointerdown="studio.selectionDraft = null"
  >
    <Transition name="scrim-fade">
      <div
        v-if="studio.isMobile && studio.railOpen"
        class="rail-scrim"
        aria-hidden="true"
        @click="studio.railOpen = false"
      />
    </Transition>

    <Transition :name="studio.isMobile ? 'rail-drawer' : ''">
      <LeftRail v-if="studio.railOpen" />
    </Transition>

    <div class="main-col" :class="{ 'has-canvas': stage.activeSpoke === 'canvas' }">
      <TopBar />

      <!-- Hub-and-Spokes Stage: Dialogue is Protagonist; Canvas / Whiteboard / Scratch expand naturally -->
      <div class="dual-core" :class="{ 'spoke-active': stage.spokeOpen }">
        <!-- Protagonist Dialogue Hub (full width when no spoke open; 44px pulse rail or 1.B auto-slide companion when spoke open) -->
        <div
          v-show="!stage.spokeOpen || stage.companionOpen"
          class="dialogue-pane"
          :class="{
            companion: stage.spokeOpen && stage.companionOpen,
            'approval-slide': stage.autoSlideApproval,
          }"
        >
          <div v-if="stage.autoSlideApproval" class="approval-slide-bar">
            <ShieldAlert :size="13" />
            <span>{{ tr("有待审批或待确认提问（处理后将自动收起还你画布焦点）") }}</span>
          </div>
          <TaskReview v-if="stage.taskSession && !stage.spokeOpen && stage.taskSession.workspaceId === studio.activeWorkspaceId"
            :key="stage.taskSession.episode.id" :session="stage.taskSession" />
          <FocusThread />
        </div>

        <button
          v-if="stage.spokeOpen && !stage.companionOpen"
          type="button"
          class="dialogue-pulse-rail"
          :class="{ running: studio.activeThread?.running, pending: stage.pendingApprovalCount > 0 }"
          :title="collapsedRailTitle"
          @click="stage.toggleCompanion()"
        >
          <ShieldAlert v-if="stage.pendingApprovalCount > 0" :size="16" class="rail-warn" />
          <Loader2 v-else-if="studio.activeThread?.running" :size="16" class="spin rail-acc" />
          <MessageSquare v-else :size="16" />
          <span class="rail-vlabel">{{ tr("对话") }}</span>
        </button>

        <!-- Active Spoke Stage -->
        <SurfaceHost v-if="stage.activeSpoke === 'canvas'" />
        <WhiteboardStage v-else-if="stage.activeSpoke === 'whiteboard'" />
        <ScheduleStage v-else-if="stage.activeSpoke === 'schedule'" :key="studio.sessionEpoch" />
        <ScratchStage v-else-if="stage.activeSpoke === 'scratch'" />
      </div>
    </div>

    <div v-if="scratch.toast" class="scratch-toast" role="status">
      {{ scratch.toast }}
      <button v-if="scratch.canUndo" type="button" @click="scratch.undo">{{ tr('撤销') }}</button>
    </div>

    <div v-if="staleAssetsDetected" class="asset-update-toast" role="alert">
      <span>{{ tr('页面资源已更新，请保存未提交的修改后刷新页面。') }}</span>
      <button type="button" class="btn btn-primary btn-sm" @click="reloadForAssetUpdate">{{ tr('刷新') }}</button>
      <button type="button" class="icon-btn" :aria-label="tr('关闭')" @click="dismissStaleAssetsNotice">×</button>
    </div>

    <AgendaNotice />
    <ShareNoticeToast />
    <BtwFloatingCard />
    <ChatSelectionBar />
    <SearchPaletteModal v-if="studio.searchOpen" @close="studio.searchOpen = false" />
    <CreateGroupModal v-if="studio.createGroupOpen" @close="studio.createGroupOpen = false" />
    <SettingsModal v-if="studio.settingsOpen"
      :login-agent-id="studio.settingsAgentAuthId"
      @close="studio.settingsOpen = false; studio.settingsAgentAuthId = ''" />
    <WorkspaceManagerModal v-if="studio.workspaceModalOpen" @close="studio.workspaceModalOpen = false" />
    <ContactsModal v-if="studio.contactsModalOpen" @close="studio.closeContactsModal()" />
  </div>
</template>

<style scoped>
.studio-root {
  display: flex;
  width: 100%;
  height: 100%;
  overflow: hidden;
  background: transparent;
  position: relative;
}

/* Beat 3: Crisp Staggered Workspace Unfold (runs right as shellReady flips true at t=380ms) */
.studio-root.is-entering :deep(.left-rail) {
  animation: shellRailEnter 380ms cubic-bezier(0.22, 1, 0.36, 1) 40ms both;
}
.studio-root.is-entering :deep(.top-bar) {
  animation: shellTopEnter 360ms cubic-bezier(0.22, 1, 0.36, 1) 80ms both;
}
.studio-root.is-entering .dual-core {
  animation: shellStageEnter 400ms cubic-bezier(0.22, 1, 0.36, 1) 110ms both;
}
@keyframes shellRailEnter {
  0% { opacity: 0; transform: translate3d(-28px, 0, 0); }
  100% { opacity: 1; transform: none; }
}
@keyframes shellTopEnter {
  0% { opacity: 0; transform: translate3d(0, -14px, 0); }
  100% { opacity: 1; transform: none; }
}
@keyframes shellStageEnter {
  0% { opacity: 0; transform: translate3d(0, 20px, 0) scale(0.99); }
  100% { opacity: 1; transform: none; }
}

@media (prefers-reduced-motion: reduce) {
  .studio-root.is-entering :deep(.left-rail),
  .studio-root.is-entering :deep(.top-bar),
  .studio-root.is-entering .dual-core {
    animation: none !important;
  }
}
.studio-root.rail-collapsed {
  --chat-content-max-width: 1180px;
}
.main-col {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  height: 100%;
  position: relative;
  z-index: 1;
  background-image: var(--glass-stage-reflection);
}
@media (min-width: 961px) {
  .main-col.has-canvas :deep(.desktop-top-bar) {
    width: min(410px, 38%);
  }
  .main-col.has-canvas .dialogue-pulse-rail + :deep(.live-canvas .canvas-header) {
    /* The 40px dialogue rail already uses part of the title's allocation. */
    margin-left: min(370px, calc(38% - 24.8px));
  }
}
.dual-core {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
  position: relative;
}
.dialogue-pane {
  flex: 1;
  min-width: 0;
  height: 100%;
  display: flex;
  flex-direction: column;
  position: relative;
  transition: width 220ms var(--ease-liquid), flex-basis 220ms var(--ease-liquid);
}
.dialogue-pane > .task-review {
  margin-top: calc(var(--topbar-height) + var(--safe-top));
}
.dialogue-pane.companion {
  flex: 0 0 min(410px, 38%);
  border-right: 1px solid color-mix(in srgb, var(--glass-border) 58%, transparent);
}
.dialogue-pane.approval-slide {
  box-shadow: inset -2px 0 0 var(--warn);
}
.approval-slide-bar {
  position: relative;
  z-index: 18;
  margin-top: calc(var(--topbar-height) + var(--safe-top));
  padding: 6px 12px;
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 500;
  background: var(--warn-soft);
  color: var(--warn);
  border-bottom: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
}
.dialogue-pulse-rail {
  width: 40px;
  flex-shrink: 0;
  padding-top: var(--topbar-height);
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  background: color-mix(in srgb, var(--glass-tint) 16%, transparent);
  border-right: 1px solid color-mix(in srgb, var(--glass-border) 48%, transparent);
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 150ms var(--ease-out), color 150ms var(--ease-out);
}
.dialogue-pulse-rail:hover {
  background: color-mix(in srgb, var(--glass-tint) 32%, transparent);
  color: var(--accent-color);
}
.dialogue-pulse-rail.pending {
  background: var(--warn-soft);
  color: var(--warn);
}
.rail-vlabel {
  font-size: 11.5px;
  font-weight: 600;
  writing-mode: vertical-rl;
  letter-spacing: 3px;
}
.rail-acc {
  color: var(--accent-color);
}
.rail-warn {
  color: var(--warn);
}
.scratch-toast button { color: var(--accent-color); padding: 6px 10px; font-weight: 600; }
.scratch-toast {
  position: fixed;
  left: 50%;
  translate: -50% 0;
  top: calc(var(--safe-top) + 54px);
  white-space: nowrap;
  z-index: 96;
  padding: 7px 14px;
  border-radius: var(--radius-pill);
  background: var(--glass-bg-dialog);
  border: 1px solid var(--glass-border-strong);
  box-shadow: var(--glass-shadow-md);
  backdrop-filter: var(--glass-blur-md);
  font-size: 12.5px;
  font-weight: 500;
  color: var(--success);
  animation: popIn 150ms var(--ease-out);
}
.asset-update-toast {
  position: fixed;
  left: 50%;
  translate: -50% 0;
  top: calc(var(--safe-top) + 54px);
  z-index: 97;
  display: flex;
  align-items: center;
  gap: 8px;
  max-width: min(560px, calc(100vw - 24px));
  padding: 7px 10px 7px 14px;
  border-radius: var(--radius-pill);
  background: var(--glass-bg-dialog);
  border: 1px solid var(--glass-border-strong);
  box-shadow: var(--glass-shadow-md);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
  font-size: 12.5px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  animation: popIn 150ms var(--ease-out);
}
.rail-scrim {
  position: fixed;
  inset: 0;
  z-index: 48;
  background: var(--bg-scrim);
  backdrop-filter: blur(6px);
  -webkit-backdrop-filter: blur(6px);
}
.scrim-fade-enter-active,
.scrim-fade-leave-active {
  transition: opacity 200ms var(--ease-out);
}
.scrim-fade-enter-from,
.scrim-fade-leave-to {
  opacity: 0;
}
.rail-drawer-enter-active,
.rail-drawer-leave-active {
  transition: transform 220ms var(--ease-out);
}
.rail-drawer-enter-from,
.rail-drawer-leave-to {
  transform: translateX(-100%);
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}
@media (max-width: 960px) {
  .dialogue-pulse-rail {
    display: none;
  }
  .dialogue-pane.companion {
    position: fixed;
    inset: 0;
    z-index: 47;
    flex: none;
    width: 100%;
    background: var(--glass-bg-surface);
  }
}
</style>
