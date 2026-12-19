<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { installKyantGlassEngine, teardownKyantGlassEngine } from '@/utils/kyantGlass'
import StillBackdrop from '@/chrome/StillBackdrop.vue'
import AmbientBackdrop from '@/chrome/AmbientBackdrop.vue'
import TurnCompletionNotice from '@/chrome/TurnCompletionNotice.vue'
import { t as tr } from '@/i18n'
import { LOGIN_HANDOFF_MS } from '@/modals/loginDirector'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import { useUiStore } from '@/stores/uiStore'

let workspaceShellPromise: Promise<typeof import('@/chrome/WorkspaceShell.vue')['default']> | null = null
const loadWorkspaceShell = () =>
  (workspaceShellPromise ??= import('@/chrome/WorkspaceShell.vue')
    .then((m) => m.default)
    .catch((err) => {
      workspaceShellPromise = null
      throw err
    }))
const WorkspaceShell = defineAsyncComponent(loadWorkspaceShell)
const LoginView = defineAsyncComponent(() => import('@/modals/LoginView.vue').then((m) => m.default))
const FileFullView = defineAsyncComponent(() => import('@/views/FileFullView.vue').then((m) => m.default))
const WhiteboardExplainView = defineAsyncComponent(() =>
  import('@/views/WhiteboardExplainView.vue').then((m) => m.default),
)

const PracticeDialog = defineAsyncComponent(() => import('@/stages/PracticeDialog.vue'))
const stage = useStageStore()
const auth = useAuthStore()
const studio = useStudioStore()
const ui = useUiStore()
const viewMode = ref(new URLSearchParams(window.location.search).get('view') || '')
const detached = computed(() => viewMode.value === 'file' || viewMode.value === 'whiteboard')
const appTitle = document.title

function openNoticeThread(threadId: string) {
  if (!studio.threadById.has(threadId)) {
    studio.setError(tr('对话不存在或已被删除'))
    return
  }
  while (ui.closeTopOverlay()) { /* Reveal the dialogue even behind stacked overlays. */ }
  void studio.jumpToThread(threadId)
  if (detached.value) {
    window.history.replaceState(null, '', window.location.pathname)
    document.title = appTitle
    viewMode.value = ''
  }
}

const loginIgniting = ref(false)
const loginAttemptPending = ref(false)
const handoffActive = ref(false)
const handoffSunRevealed = ref(false)
const shellReady = ref(false)
const arrivalTick = ref(0)

let sunRevealTimer: number | null = null
let shellMountTimer: number | null = null
let handoffDoneTimer: number | null = null

function clearHandoffTimers() {
  if (sunRevealTimer !== null) {
    window.clearTimeout(sunRevealTimer)
    sunRevealTimer = null
  }
  if (shellMountTimer !== null) {
    window.clearTimeout(shellMountTimer)
    shellMountTimer = null
  }
  if (handoffDoneTimer !== null) {
    window.clearTimeout(handoffDoneTimer)
    handoffDoneTimer = null
  }
}

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

const showAmbient = computed(
  () => !auth.user || handoffActive.value || !detached.value,
)
const ambientRunning = computed(() =>
  !auth.user ? loginIgniting.value : Boolean(studio.activeThread?.running),
)
const hideDaySun = computed(
  () => !auth.user || (handoffActive.value && !handoffSunRevealed.value),
)

watch(
  () => auth.user,
  (nextUser, prevUser) => {
    clearHandoffTimers()
    if (nextUser && !prevUser && loginAttemptPending.value) {
      // Clean zero-pause handoff timeline:
      // 0..500ms: Card exits (0..220ms) + uninterrupted GPU dolly & continuous X/Y parabolic sun flight (20..500ms)
      // 350ms: Lightweight 1-class flip starts zenith sun catching the incoming arc (0ms JS cost, no mount hitch!)
      // 500ms: Soaring sun has arrived -> mount WorkspaceShell & stagger-unfold rail/topbar/stage cleanly
      // 920ms: Unmount LoginView
      loginAttemptPending.value = false
      loginIgniting.value = false
      if (auth.visualStyle === 'still' || prefersReducedMotion()) {
        handoffActive.value = false
        handoffSunRevealed.value = true
        shellReady.value = true
        return
      }
      handoffActive.value = true
      handoffSunRevealed.value = false
      shellReady.value = false

      sunRevealTimer = window.setTimeout(() => {
        handoffSunRevealed.value = true
        arrivalTick.value++
        sunRevealTimer = null
      }, 350)

      shellMountTimer = window.setTimeout(() => {
        shellReady.value = true
        shellMountTimer = null
      }, 500)

      handoffDoneTimer = window.setTimeout(() => {
        handoffActive.value = false
        handoffDoneTimer = null
      }, LOGIN_HANDOFF_MS)
    } else if (!nextUser) {
      loginAttemptPending.value = false
      loginIgniting.value = false
      handoffActive.value = false
      handoffSunRevealed.value = false
      shellReady.value = false
    } else {
      loginAttemptPending.value = false
      loginIgniting.value = false
      handoffActive.value = false
      handoffSunRevealed.value = true
      shellReady.value = true
    }
  },
)

onMounted(() => {
  // Keep the DOM and the refraction engine in sync, including in detached views.
  watch(() => auth.visualStyle, (style) => {
    document.documentElement.dataset.visualStyle = style
    if (style === 'still') teardownKyantGlassEngine()
    else installKyantGlassEngine()
  }, { immediate: true })
  window.addEventListener('storage', auth.syncVisualStyle)
  // Prefetch the main workspace chunk in parallel with `/api/auth/me` on authenticated boot
  // to eliminate the serial hydrate -> import WorkspaceShell waterfall.
  if (!detached.value) {
    void loadWorkspaceShell()
  }
  void auth.hydrate()
})

onBeforeUnmount(() => {
  window.removeEventListener('storage', auth.syncVisualStyle)
  teardownKyantGlassEngine()
  delete document.documentElement.dataset.visualStyle
  clearHandoffTimers()
})

function onLoginStart() {
  loginAttemptPending.value = true
  // Prefetch main workspace chunk during the 500ms login-handoff animation so mount is instant.
  void loadWorkspaceShell()
}
</script>

<template>
  <AmbientBackdrop
    v-if="auth.visualStyle === 'flow' && showAmbient"
    :running="ambientRunning"
    :hide-day-sun="hideDaySun"
    :arrival-tick="arrivalTick"
    :thread-key="auth.user ? studio.activeThreadId : ''"
    :switch-origin="auth.user ? studio.threadSwitchOrigin : null"
  />
  <StillBackdrop
    v-else-if="auth.visualStyle === 'still' && auth.user && showAmbient"
    :dark="auth.theme === 'dark'"
  />
  <TurnCompletionNotice
    v-if="auth.user"
    :key="studio.sessionEpoch"
    :signal="studio.lastTurnCompleted"
    :thread-title="studio.threadById.get(studio.lastTurnCompleted?.threadId || '')?.title"
    @open-thread="openNoticeThread"
  />
  <div v-if="!auth.ready" class="boot-screen" data-native-drag="true">正在加载 im 小明…</div>
  <template v-else>
    <!-- Mounted at t=380ms (right after login card blur exits) so dolly-in stays locked 60fps -->
    <FileFullView :key="'file-' + studio.sessionEpoch" v-if="auth.user && shellReady && viewMode === 'file'" />
    <WhiteboardExplainView :key="'whiteboard-' + studio.sessionEpoch" v-else-if="auth.user && shellReady && viewMode === 'whiteboard'" />
    <WorkspaceShell :key="'shell-' + studio.sessionEpoch" v-else-if="auth.user && shellReady" :entering="handoffActive" />

    <PracticeDialog v-if="auth.user && shellReady && stage.practiceSeed" :seed="stage.practiceSeed"
      :key="'practice-' + studio.sessionEpoch" @close="stage.practiceSeed = null" />

    <LoginView
      v-if="!auth.user || handoffActive"
      :exiting="handoffActive"
      @login-start="onLoginStart"
      @igniting="loginIgniting = $event"
    />
  </template>
</template>

<style scoped>
.boot-screen {
  position: relative;
  z-index: 2;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--ink-muted);
  font-size: 13.5px;
}
</style>
