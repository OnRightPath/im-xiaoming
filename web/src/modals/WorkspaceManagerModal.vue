<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, ref } from 'vue'
import { FolderOpen, FolderPlus, HardDrive, RotateCcw, X } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useModalDialog } from '@/utils/useModalDialog'
import WorkspaceCreatePane from './workspace/WorkspaceCreatePane.vue'
import WorkspaceListPane from './workspace/WorkspaceListPane.vue'
import WorkspaceMountPane from './workspace/WorkspaceMountPane.vue'
import { buildWorkspacePathMap, type WorkspaceToast } from './workspace/workspacePath'

const emit = defineEmits<{ close: [] }>()
const auth = useAuthStore()
const studio = useStudioStore()

type TabKind = 'manage' | 'mount' | 'create'

const activeTab = ref<TabKind>(
  studio.workspaceModalTab === 'create' || studio.workspaceModalTab === 'mount'
    ? studio.workspaceModalTab
    : 'manage',
)

const dialogEl = ref<HTMLElement | null>(null)
const listPaneRef = ref<InstanceType<typeof WorkspaceListPane> | null>(null)
const mountPaneRef = ref<InstanceType<typeof WorkspaceMountPane> | null>(null)
const createPaneRef = ref<InstanceType<typeof WorkspaceCreatePane> | null>(null)

const listSelectionCount = ref(0)
const toast = ref<WorkspaceToast | null>(null)
let toastTimer: ReturnType<typeof setTimeout> | null = null

const epoch = studio.sessionEpoch
let disposed = false
const sameSession = () => !disposed && studio.sessionEpoch === epoch

const isAdmin = computed(() => auth.user?.role === 'admin')
const defaultProjectRoot = computed(() =>
  String(studio.kernelInfo?.defaultProjectRoot || studio.kernelInfo?.workspaceRoot || ''),
)
const personalWorkspaceRoot = computed(() => String(studio.kernelInfo?.workspaceRoot || ''))
const workspacePathMap = computed(() => buildWorkspacePathMap(studio.projected.workspaces))

function switchTab(next: TabKind) {
  if (activeTab.value === next) return
  activeTab.value = next
  if (next !== 'manage') {
    listSelectionCount.value = 0
  }
}

function showToast(payload: WorkspaceToast) {
  if (!sameSession()) return
  toast.value = payload
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    toast.value = null
    toastTimer = null
  }, payload.durationMs ?? (payload.onUndo ? 5000 : 3200))
}

async function triggerToastUndo() {
  const fn = toast.value?.onUndo
  toast.value = null
  if (toastTimer) {
    clearTimeout(toastTimer)
    toastTimer = null
  }
  if (fn) await fn()
}

async function openProject(wsId: string) {
  if (!wsId) return
  await studio.setRailFilterWorkspace(wsId)
  if (sameSession()) emit('close')
}

function onBatchMounted(payload: WorkspaceToast) {
  activeTab.value = 'manage'
  showToast(payload)
}

function dismissTopLayer(): boolean {
  if (activeTab.value === 'manage' && listPaneRef.value?.hasActiveEdit()) {
    listPaneRef.value.cancelActiveEdit()
    return true
  }
  if (activeTab.value === 'mount' && mountPaneRef.value?.hasActiveEdit()) {
    mountPaneRef.value.cancelActiveEdit()
    return true
  }
  if (activeTab.value === 'create' && createPaneRef.value?.hasActiveEdit()) {
    createPaneRef.value.cancelActiveEdit()
    return true
  }
  emit('close')
  return true
}

useModalDialog({
  containerRef: dialogEl,
  autoFocus: false,
  onDismiss: dismissTopLayer,
})

onBeforeUnmount(() => {
  disposed = true
  if (toastTimer) clearTimeout(toastTimer)
})
</script>

<template>
  <div
    ref="dialogEl"
    class="ws-backdrop"
    role="dialog"
    aria-modal="true"
    :aria-label="tr('项目与归档管理')"
    tabindex="-1"
    @mousedown.self="emit('close')"
  >
    <section class="crystal-island ws-sheet" data-kyant-glass="card">
      <!-- Flat Single-Row Header: Direct Peer Mode Tabs + Close -->
      <header class="ws-head">
        <nav class="ws-tabs" role="tablist" :aria-label="tr('项目操作')">
          <button
            type="button"
            role="tab"
            class="ws-tab"
            :class="{ active: activeTab === 'manage' }"
            :aria-selected="activeTab === 'manage'"
            @click="switchTab('manage')"
          >
            <FolderOpen :size="14.5" class="ws-tab-ic" />
            <span>{{ tr('项目') }}</span>
            <span class="ws-tab-cnt">{{ studio.projected.workspaces.length }}</span>
          </button>

          <button
            type="button"
            role="tab"
            class="ws-tab"
            :class="{ active: activeTab === 'mount' }"
            :aria-selected="activeTab === 'mount'"
            @click="switchTab('mount')"
          >
            <HardDrive :size="14.5" class="ws-tab-ic" />
            <span>{{ tr('挂载目录') }}</span>
          </button>

          <button
            type="button"
            role="tab"
            class="ws-tab"
            :class="{ active: activeTab === 'create' }"
            :aria-selected="activeTab === 'create'"
            @click="switchTab('create')"
          >
            <FolderPlus :size="14.5" class="ws-tab-ic" />
            <span>{{ tr('新建项目') }}</span>
          </button>
        </nav>

        <button
          type="button"
          class="icon-btn ws-close-btn"
          :title="tr('关闭')"
          :aria-label="tr('关闭')"
          @click="emit('close')"
        >
          <X :size="16" />
        </button>
      </header>

      <!-- Active Peer View (Zero Stacked Drawers / Zero Nested Modals) -->
      <WorkspaceListPane
        v-if="activeTab === 'manage'"
        ref="listPaneRef"
        :default-project-root="defaultProjectRoot"
        :personal-workspace-root="personalWorkspaceRoot"
        :same-session="sameSession"
        @open-project="openProject"
        @switch-tab="switchTab"
        @toast="showToast"
        @selection-change="listSelectionCount = $event"
      />

      <WorkspaceMountPane
        v-else-if="activeTab === 'mount'"
        ref="mountPaneRef"
        :is-admin="isAdmin"
        :default-project-root="defaultProjectRoot"
        :personal-workspace-root="personalWorkspaceRoot"
        :workspace-path-map="workspacePathMap"
        :same-session="sameSession"
        @close="emit('close')"
        @open-project="openProject"
        @batch-mounted="onBatchMounted"
        @toast="showToast"
      />

      <WorkspaceCreatePane
        v-else
        ref="createPaneRef"
        :is-admin="isAdmin"
        :default-project-root="defaultProjectRoot"
        :personal-workspace-root="personalWorkspaceRoot"
        :workspace-path-map="workspacePathMap"
        :same-session="sameSession"
        @close="emit('close')"
        @open-project="openProject"
      />

      <!-- Floating Capsule Toast (with optional 5s Undo) -->
      <Transition name="ws-toast-fade">
        <div
          v-if="toast"
          class="ws-toast"
          :class="{
            err: toast.tone === 'err',
            lifted: activeTab === 'manage' && listSelectionCount > 0,
          }"
          role="status"
        >
          <span class="ws-toast-dot" aria-hidden="true" />
          <span class="ws-toast-text">{{ toast.text }}</span>
          <button
            v-if="toast.onUndo"
            type="button"
            class="ws-toast-undo"
            @click="triggerToastUndo"
          >
            <RotateCcw :size="11.5" />
            <span>{{ toast.undoLabel || tr('撤销') }}</span>
          </button>
        </div>
      </Transition>
    </section>
  </div>
</template>

<style scoped>
.ws-backdrop {
  position: fixed;
  inset: 0;
  z-index: 82;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px 20px;
  background: var(--glass-search-backdrop);
  animation: wsBackdropIn 170ms var(--ease-out);
}

@keyframes wsBackdropIn {
  from { opacity: 0; }
  to { opacity: 1; }
}

.ws-sheet {
  position: relative;
  width: min(740px, 100%);
  height: min(600px, calc(100dvh - 48px));
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
  border: none;
  border-radius: 22px;
  background: var(--glass-search-island-bg);
  box-shadow: var(--glass-search-island-shadow);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
  animation: wsFloatIn 190ms var(--ease-out);
}

@keyframes wsFloatIn {
  from {
    transform: translate3d(0, 8px, 0) scale(0.988);
  }
  to {
    transform: translate3d(0, 0, 0) scale(1);
  }
}

.ws-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 13px 16px 12px 20px;
  border-bottom: 1px solid var(--mon-grid-line);
  flex-shrink: 0;
}

.ws-tabs {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 3px;
  border-radius: 13px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}

.ws-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 30px;
  padding: 0 13px;
  border-radius: 10px;
  font-size: var(--ui-font-control);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), box-shadow 150ms var(--ease-liquid);
}
.ws-tab:hover {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-tab.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 600;
}
.ws-tab-ic {
  opacity: 0.78;
  flex-shrink: 0;
}
.ws-tab.active .ws-tab-ic {
  color: var(--accent-color);
  opacity: 1;
}
.ws-tab-cnt {
  font-family: var(--font-mono);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ws-tab.active .ws-tab-cnt {
  color: var(--accent-color);
}

.ws-close-btn {
  width: 30px;
  height: 30px;
  border-radius: 50%;
  flex-shrink: 0;
}

/* Floating Capsule Toast */
.ws-toast {
  position: absolute;
  left: 50%;
  bottom: 16px;
  transform: translateX(-50%);
  z-index: 22;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: calc(100% - 36px);
  padding: 7px 14px;
  border-radius: 999px;
  background: var(--glass-bg-dialog);
  border: 1px solid var(--glass-border-strong);
  box-shadow: var(--glass-shadow-md);
  font-size: 12.5px;
  font-weight: 550;
  color: var(--success);
  pointer-events: auto;
}
.ws-toast.lifted {
  bottom: 66px;
}
.ws-toast.err {
  color: var(--danger);
  border-color: color-mix(in srgb, var(--danger) 36%, var(--glass-border-strong));
}
.ws-toast-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}
.ws-toast-text {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ws-toast.err .ws-toast-text {
  color: var(--danger);
}
.ws-toast-undo {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 9px;
  border-radius: 999px;
  font-size: 11.5px;
  font-weight: 650;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 13%, transparent);
  flex-shrink: 0;
}
.ws-toast-undo:hover {
  background: color-mix(in srgb, var(--accent-color) 22%, transparent);
}

.ws-toast-fade-enter-active,
.ws-toast-fade-leave-active {
  transition: opacity 160ms var(--ease-out), transform 180ms var(--ease-liquid);
}
.ws-toast-fade-enter-from,
.ws-toast-fade-leave-to {
  opacity: 0;
  transform: translate(-50%, 8px);
}

@media (max-width: 768px) {
  .ws-backdrop {
    padding: 0;
  }
  .ws-sheet {
    width: 100%;
    height: 100dvh;
    border-radius: 0;
    padding-top: var(--safe-top);
    padding-bottom: var(--safe-bottom);
  }
  .ws-head {
    padding: 10px 12px 10px 14px;
  }
  .ws-tab {
    padding: 0 10px;
    font-size: 12.5px;
  }
}
</style>
