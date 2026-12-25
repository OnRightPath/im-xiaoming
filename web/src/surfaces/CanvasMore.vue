<script setup lang="ts">
import { lastFileChange } from '@/kernel/workspaceEvents'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Brain, CalendarPlus, Activity, Code2, Download, ExternalLink, Eye, FileCode2, GitCompare, MoreHorizontal, RefreshCw, TerminalSquare } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import { apiGet } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'

defineProps<{
  web: boolean
  spreadsheet: boolean
  source: boolean
  compare: boolean
  before: boolean
  downloadHref?: string
}>()
defineEmits<{ files: []; source: []; compare: []; reload: []; external: [] }>()

const stage = useStageStore()
const studio = useStudioStore()
const open = ref(false)
const button = ref<HTMLButtonElement | null>(null)
const root = ref<HTMLElement | null>(null)
const dirty = ref(false)

function close(restore = false) {
  if (!open.value) return false
  open.value = false
  if (restore) button.value?.focus({ preventScroll: true })
  return true
}
function outside(event: Event) {
  if (!root.value?.contains(event.target as Node)) close()
}
function escape(event: KeyboardEvent) {
  if (event.key === 'Escape' && close(true)) {
    event.preventDefault()
    event.stopPropagation()
  }
}
watch(open, (active, _, cleanup) => {
  if (!active) return
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('focusin', outside)
  window.addEventListener('keydown', escape, true)
  window.addEventListener('blur', dismiss)
  cleanup(() => {
    document.removeEventListener('pointerdown', outside, true)
    document.removeEventListener('focusin', outside)
    window.removeEventListener('keydown', escape, true)
    window.removeEventListener('blur', dismiss)
  })
})
function dismiss() { close() }
let unregister: (() => void) | undefined
onMounted(() => { unregister = registerNativeOverlayCloser(() => close(true)) })
onBeforeUnmount(() => unregister?.())
watch([() => studio.activeFilePath, () => stage.canvasLens], dismiss)

const ownerUserId = computed(() => studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId)
const isThreadOnlyShare = computed(() =>
  Boolean(studio.activeWorkspace?.threadOnlyShare || (studio.activeThread?.shareSource === 'thread' && !studio.activeWorkspaceOwnerUserId)),
)
const canOpenTerminal = computed(() => studio.canOpenTerminal !== false)
const canLaunchPractice = computed(() => !studio.isActiveCanvasReadOnly && !ownerUserId.value)
const ownScheduleWorkspaceId = computed(() => {
  if (ownerUserId.value) return ''
  const candidate = studio.fileOpenRequest?.workspaceId || studio.activeWorkspaceId
  if (!candidate) return ''
  return studio.isOwnWorkspace ? (studio.isOwnWorkspace(candidate) ? candidate : '') : (candidate.startsWith('shared:') ? '' : candidate)
})

// Coalesce a burst of workspace events into one lightweight status request.
const revision = () => lastFileChange(studio.activeRecentEvents ?? studio.projected.recentEvents, studio.activeWorkspace?.id)?.seq
watch([() => studio.activeWorkspace?.id, ownerUserId, isThreadOnlyShare, () => studio.lastTurnCompleted?.seq, revision,
  () => stage.canvasLens, open], ([id, owner, threadOnly], previous, cleanup) => {
  if (previous?.[0] !== id || previous?.[1] !== owner) dirty.value = false
  if (!id || threadOnly) return
  const ctrl = new AbortController()
  const timer = setTimeout(async () => {
    try {
      const qs = new URLSearchParams({ workspaceId: id })
      if (owner) qs.set('ownerUserId', String(owner))
      const data = await apiGet<{ status: { clean: boolean } }>(
        '/api/query/git/status?' + qs.toString(), { signal: ctrl.signal })
      if (!ctrl.signal.aborted) dirty.value = data.status?.clean === false
    } catch {
      if (!ctrl.signal.aborted) dirty.value = false
    }
  }, 240)
  cleanup(() => { clearTimeout(timer); ctrl.abort() })
}, { immediate: true })
</script>

<template>
  <div ref="root" class="canvas-more">
    <button ref="button" type="button" class="icon-btn canvas-more-trigger" :class="{ active: open }"
      :aria-expanded="open" :aria-label="tr('画布工具')" :title="tr('画布工具')" @click="open = !open">
      <MoreHorizontal :size="18" />
      <i v-if="dirty && stage.canvasLens !== 'diff'" class="change-dot" :title="tr('变更')" />
    </button>
    <div v-if="open" class="popover-menu canvas-menu" role="group" :aria-label="tr('画布工具')"
      @click="close(true)">
      <template v-if="stage.canvasLens === 'files' && studio.activeFilePath">
        <button v-if="web || spreadsheet" type="button" class="popover-item view-source" @click="$emit('source')">
          <Eye v-if="source" /><Code2 v-else />
          {{ source ? (spreadsheet ? tr('表格') : tr('预览')) : tr('源码') }}
        </button>
        <button v-if="web && !source && compare" type="button" class="popover-item" @click="$emit('compare')">
          <Eye />{{ before ? tr('预览') : tr('对照改前') }}
        </button>
        <button v-if="web && !source" type="button" class="popover-item" @click="$emit('reload')">
          <RefreshCw />{{ tr('重新渲染预览') }}
        </button>
        <button type="button" class="popover-item" @click="stage.openSchedule({
          text: tr('审核 {0}', [studio.activeFilePath]), source: { kind: 'canvas', ref: studio.activeFilePath, workspaceId: ownScheduleWorkspaceId }
        }, studio.isMobile)">
          <CalendarPlus />{{ tr('加入日程') }}
        </button>
        <a v-if="downloadHref" :href="downloadHref" class="popover-item" download>
          <Download />{{ tr('下载文件') }}
        </a>
        <button type="button" class="popover-item" @click="$emit('external')">
          <ExternalLink />{{ tr('在新标签页全屏打开') }}
        </button>
        <div class="popover-sep" />
      </template>
      <button v-if="canLaunchPractice" type="button" class="popover-item" @click="stage.practiceSeed = { graphView: 'auto',
        workspaceId: ownScheduleWorkspaceId, threadId: studio.activeThreadId
      }"><Brain />{{ tr('学习练习') }}</button>
      <button type="button" class="popover-item" @click="$emit('files')">
        <FileCode2 />{{ tr('文件') }}
      </button>
      <button v-if="stage.canvasLens !== 'diff'" type="button" class="popover-item" @click="stage.canvasLens = 'diff'">
        <GitCompare />{{ tr('变更') }}<i v-if="dirty" class="change-dot" />
      </button>
      <button v-if="stage.canvasLens !== 'terminal' && canOpenTerminal" type="button" class="popover-item" @click="stage.canvasLens = 'terminal'">
        <TerminalSquare />{{ tr('终端') }}
      </button>
      <button v-if="stage.canvasLens !== 'monitor'" type="button" class="popover-item" @click="stage.canvasLens = 'monitor'">
        <Activity />{{ tr('服务器监测') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.canvas-more, .canvas-more-trigger { position: relative; }
.canvas-more-trigger { width: var(--canvas-hit); height: var(--canvas-hit); }
.canvas-more-trigger.active { background: var(--accent-soft); color: var(--accent-color); }
.change-dot { display: block; width: 6px; height: 6px; background: var(--accent-color); border-radius: 50%; }
.canvas-more-trigger .change-dot { position: absolute; right: 4px; top: 5px; }
.canvas-menu {
  position: absolute;
  top: calc(100% + 5px);
  right: 0;
  width: max-content;
  min-width: 178px;
  max-width: min(245px, 75vw);
  max-height: calc(100dvh - var(--topbar-height) - var(--safe-top) - var(--safe-bottom) - 20px);
  overflow: auto;
  overscroll-behavior: contain;
}
.canvas-menu :is(button, a) { min-height: max(var(--canvas-hit), var(--ui-menu-item-h)); }
</style>
