<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, nextTick, ref } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ArrowUpDown,
  Check,
  Folder,
  FolderOpen,
  FolderPlus,
  HardDrive,
  Loader2,
  Pencil,
  Search,
  Share2,
  Sparkles,
  Trash2,
  X,
} from 'lucide-vue-next'
import type { WorkspaceView } from '@/kernel/types'
import { useStudioStore } from '@/stores/studio'
import { compareIsoDesc } from '@/utils/formatters'
import { handleEnterKey } from '@/utils/imeGuard'
import { useConfirmAction } from '@/utils/useConfirmAction'
import { formatCompactPath, type WorkspaceToast } from './workspacePath'

const SharePopover = defineAsyncComponent(() => import('@/components/SharePopover.vue'))

const props = defineProps<{
  defaultProjectRoot: string
  personalWorkspaceRoot: string
  sameSession: () => boolean
}>()

const emit = defineEmits<{
  'open-project': [workspaceId: string]
  'switch-tab': [tab: 'create' | 'mount']
  toast: [payload: WorkspaceToast]
  'selection-change': [count: number]
}>()

const studio = useStudioStore()

type ViewKind = 'active' | 'idle' | 'archived'
type SortKind = 'recent' | 'name' | 'threads'

const activeView = ref<ViewKind>('active')
const sortBy = ref<SortKind>('recent')
const searchQuery = ref('')

// Selection & batch state
const selectedIds = ref<string[]>([])
const lastSelectedId = ref('')
const batchBusy = ref(false)
const busyIds = ref<Set<string>>(new Set())

// Inline rename state
const editingId = ref('')
const editingName = ref('')
const renameSaving = ref(false)
const renameInputEl = ref<HTMLInputElement | null>(null)
const shareTargetWs = ref<WorkspaceView | null>(null)
const shareAnchorEl = ref<HTMLElement | null>(null)
function setRenameInputEl(el: unknown) {
  renameInputEl.value = el instanceof HTMLInputElement ? el : null
}

function canShareWorkspace(w: WorkspaceView): boolean {
  if (w.id === 'ws-default' || w.archived) return false
  const meta = studio.ownShares.workspaces[w.id]
  return meta ? meta.canShare : true
}

function shareTooltip(w: WorkspaceView): string {
  if (w.id === 'ws-default') return tr('默认工作区不支持共享')
  if (!canShareWorkspace(w)) return tr('仅管理员可共享宿主机目录')
  const cnt = studio.ownShares.workspaces[w.id]?.sharedWith?.length || 0
  return cnt > 0 ? tr('共享项目（已共享给 {0} 人）', [cnt]) : tr('共享项目')
}

function openShare(w: WorkspaceView, e: MouseEvent) {
  if (!canShareWorkspace(w)) return
  if (shareTargetWs.value?.id === w.id) {
    shareTargetWs.value = null
    shareAnchorEl.value = null
    return
  }
  shareTargetWs.value = w
  shareAnchorEl.value = e.currentTarget as HTMLElement | null
}

function closeShare() {
  shareTargetWs.value = null
  shareAnchorEl.value = null
}

// Inline two-step confirm state
const confirmDelete = useConfirmAction(3500)
const confirmArchive = useConfirmAction(3500)
const confirmDeleteId = confirmDelete.armedId
const confirmArchiveId = confirmArchive.armedId

function updateSelection(next: string[]) {
  selectedIds.value = next
  emit('selection-change', next.length)
}

const lastActiveByWorkspace = computed(() => {
  const map: Record<string, string> = {}
  for (const t of studio.projected.threads) {
    if (t.archived) continue
    const wid = t.workspaceId || 'ws-default'
    if (!map[wid] || t.updatedAt > map[wid]) {
      map[wid] = t.updatedAt
    }
  }
  return map
})

const anyRunningActive = computed(() =>
  studio.activeWorkspaces.some((w) => (studio.runningCountByWorkspace[w.id] || 0) > 0),
)

const idleWorkspaces = computed(() =>
  studio.activeWorkspaces.filter(
    (w) => w.id !== 'ws-default' && (studio.threadCountByWorkspace[w.id] || 0) === 0,
  ),
)

const trulyEmptyIdleIds = computed(() =>
  idleWorkspaces.value
    .filter(
      (w) =>
        (studio.archivedThreadCountByWorkspace[w.id] || 0) === 0 &&
        (studio.runningCountByWorkspace[w.id] || 0) === 0,
    )
    .map((w) => w.id),
)

const displayedList = computed<WorkspaceView[]>(() => {
  const source =
    activeView.value === 'active'
      ? studio.activeWorkspaces
      : activeView.value === 'idle'
        ? idleWorkspaces.value
        : studio.archivedWorkspaces
  const q = searchQuery.value.trim().toLowerCase()
  const filtered = q
    ? source.filter(
        (w) =>
          w.name.toLowerCase().includes(q) ||
          (w.path || '').toLowerCase().includes(q),
      )
    : source.slice()

  filtered.sort((a, b) => {
    if (sortBy.value === 'name') {
      return a.name.localeCompare(b.name, 'zh-Hans-CN', { numeric: true, sensitivity: 'base' })
    }
    if (sortBy.value === 'threads') {
      const aActive = studio.threadCountByWorkspace[a.id] || 0
      const bActive = studio.threadCountByWorkspace[b.id] || 0
      if (bActive !== aActive) return bActive - aActive
      const aArch = studio.archivedThreadCountByWorkspace[a.id] || 0
      const bArch = studio.archivedThreadCountByWorkspace[b.id] || 0
      if (bArch !== aArch) return bArch - aArch
      return compareIsoDesc(
        lastActiveByWorkspace.value[a.id] || a.createdAt,
        lastActiveByWorkspace.value[b.id] || b.createdAt,
      )
    }
    const aRun = studio.runningCountByWorkspace[a.id] || 0
    const bRun = studio.runningCountByWorkspace[b.id] || 0
    if ((aRun > 0) !== (bRun > 0)) return aRun > 0 ? -1 : 1
    const aTs = lastActiveByWorkspace.value[a.id] || a.createdAt
    const bTs = lastActiveByWorkspace.value[b.id] || b.createdAt
    return compareIsoDesc(aTs, bTs)
  })
  return filtered
})

const sortLabel = computed(() => {
  if (sortBy.value === 'name') return tr('名称')
  if (sortBy.value === 'threads') return tr('对话数')
  return tr('最近活跃')
})

function cycleSort() {
  const order: SortKind[] = ['recent', 'name', 'threads']
  const idx = order.indexOf(sortBy.value)
  sortBy.value = order[(idx + 1) % order.length]
}

const allVisibleSelected = computed(() => {
  if (!displayedList.value.length) return false
  const set = new Set(selectedIds.value)
  return displayedList.value.every((w) => set.has(w.id))
})

function compactPathOf(p?: string) {
  return formatCompactPath(p, {
    personalWorkspaceRoot: props.personalWorkspaceRoot,
    defaultProjectRoot: props.defaultProjectRoot,
  })
}

function formatShortDate(ts?: string) {
  if (!ts) return tr('暂无活动')
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  const diffDays = Math.floor((Date.now() - d.getTime()) / 86400000)
  if (diffDays <= 0) return tr('今天活跃')
  if (diffDays === 1) return tr('昨天活跃')
  if (diffDays < 30) return tr('{0} 天前', [diffDays])
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`
}

function threadSummaryOf(w: WorkspaceView): string {
  const active = studio.threadCountByWorkspace[w.id] || 0
  const archived = studio.archivedThreadCountByWorkspace[w.id] || 0
  if (active > 0) return tr('{0} 对话', [active])
  if (archived > 0) return tr('仅含 {0} 条已归档对话', [archived])
  return tr('无对话')
}

function markBusy(id: string, on: boolean) {
  const next = new Set(busyIds.value)
  if (on) next.add(id)
  else next.delete(id)
  busyIds.value = next
}

function clearConfirmTimers() {
  confirmDelete.reset()
  confirmArchive.reset()
}

function switchView(next: ViewKind) {
  activeView.value = next
  updateSelection([])
  lastSelectedId.value = ''
  editingId.value = ''
  clearConfirmTimers()
}

function onRowClick(wsId: string) {
  if (!wsId || editingId.value === wsId) return
  emit('open-project', wsId)
}

function toggleSelect(id: string, e?: MouseEvent) {
  const list = displayedList.value
  if (e?.shiftKey && lastSelectedId.value && lastSelectedId.value !== id) {
    const start = list.findIndex((w) => w.id === lastSelectedId.value)
    const end = list.findIndex((w) => w.id === id)
    if (start >= 0 && end >= 0) {
      const [lo, hi] = start < end ? [start, end] : [end, start]
      const merged = new Set(selectedIds.value)
      for (let i = lo; i <= hi; i++) merged.add(list[i].id)
      updateSelection(Array.from(merged))
      lastSelectedId.value = id
      return
    }
  }
  if (selectedIds.value.includes(id)) {
    updateSelection(selectedIds.value.filter((x) => x !== id))
  } else {
    updateSelection([...selectedIds.value, id])
  }
  lastSelectedId.value = id
}

function toggleSelectAllVisible() {
  if (allVisibleSelected.value) {
    const visibleSet = new Set(displayedList.value.map((w) => w.id))
    updateSelection(selectedIds.value.filter((id) => !visibleSet.has(id)))
  } else {
    const merged = new Set(selectedIds.value)
    for (const w of displayedList.value) merged.add(w.id)
    updateSelection(Array.from(merged))
  }
}

function selectIdleEmpty() {
  const targetIds = trulyEmptyIdleIds.value.length
    ? trulyEmptyIdleIds.value
    : idleWorkspaces.value
        .filter((w) => (studio.runningCountByWorkspace[w.id] || 0) === 0)
        .map((w) => w.id)
  updateSelection([...targetIds])
}

// ── Inline Rename ──
function startRename(w: WorkspaceView) {
  clearConfirmTimers()
  editingId.value = w.id
  editingName.value = w.name
  void nextTick(() => {
    renameInputEl.value?.focus()
    renameInputEl.value?.select()
  })
}

function cancelRename() {
  editingId.value = ''
  editingName.value = ''
}

async function commitRename(w: WorkspaceView) {
  if (renameSaving.value) return
  const next = editingName.value.trim()
  if (!next || next === w.name) {
    cancelRename()
    return
  }
  renameSaving.value = true
  try {
    const ok = await studio.renameWorkspace(w.id, next)
    if (!props.sameSession()) return
    if (ok) {
      cancelRename()
      emit('toast', { text: tr('已重命名为「{0}」', [next]), tone: 'ok' })
    } else {
      emit('toast', { text: studio.lastError || tr('重命名项目失败'), tone: 'err' })
    }
  } finally {
    renameSaving.value = false
  }
}

// ── Single Archive / Restore ──
async function onClickArchiveToggle(w: WorkspaceView) {
  if (busyIds.value.has(w.id)) return
  const nextArchived = !w.archived
  const running = studio.runningCountByWorkspace[w.id] || 0

  if (nextArchived && running > 0) {
    confirmDelete.reset()
    if (!confirmArchive.armOrConfirm(w.id)) return
  } else {
    confirmArchive.reset()
  }
  markBusy(w.id, true)
  try {
    const ok = await studio.setWorkspaceArchived(w.id, nextArchived)
    if (!props.sameSession()) return
    if (!ok) {
      emit('toast', {
        text: studio.lastError || (nextArchived ? tr('归档项目失败') : tr('恢复项目失败')),
        tone: 'err',
      })
      return
    }
    updateSelection(selectedIds.value.filter((id) => id !== w.id))
    emit('toast', {
      text: nextArchived ? tr('已归档「{0}」', [w.name]) : tr('已恢复「{0}」', [w.name]),
      tone: 'ok',
      undoLabel: tr('撤销'),
      onUndo: async () => {
        const undone = await studio.setWorkspaceArchived(w.id, !nextArchived)
        if (props.sameSession()) {
          emit('toast', {
            text: undone ? tr('已撤销操作') : studio.lastError || tr('撤销失败'),
            tone: undone ? 'ok' : 'err',
          })
        }
      },
    })
  } finally {
    markBusy(w.id, false)
  }
}

// ── Single Remove (Two-Step Inline Confirm) ──
async function onClickRemove(w: WorkspaceView) {
  if (studio.projected.workspaces.length <= 1 || busyIds.value.has(w.id)) return
  confirmArchive.reset()
  if (!confirmDelete.armOrConfirm(w.id)) return
  markBusy(w.id, true)
  try {
    const ok = await studio.deleteWorkspace(w.id)
    if (!props.sameSession()) return
    if (!ok) {
      emit('toast', { text: studio.lastError || tr('移除项目失败'), tone: 'err' })
      return
    }
    updateSelection(selectedIds.value.filter((id) => id !== w.id))
    emit('toast', { text: tr('已从列表移除「{0}」（磁盘文件已保留）', [w.name]), tone: 'ok' })
  } finally {
    markBusy(w.id, false)
  }
}

// ── Batch Archive / Restore ──
async function runBatchArchive(archived: boolean) {
  if (!selectedIds.value.length || batchBusy.value) return
  const ids = [...selectedIds.value]
  batchBusy.value = true
  try {
    const ok = await studio.batchArchiveWorkspaces(ids, archived)
    if (!props.sameSession()) return
    if (!ok) {
      emit('toast', {
        text: studio.lastError || (archived ? tr('批量归档失败') : tr('批量恢复失败')),
        tone: 'err',
      })
      return
    }
    updateSelection([])
    lastSelectedId.value = ''
    emit('toast', {
      text: archived
        ? tr('已批量归档 {0} 个项目', [ids.length])
        : tr('已批量恢复 {0} 个项目', [ids.length]),
      tone: 'ok',
      undoLabel: tr('撤销'),
      onUndo: async () => {
        const undone = await studio.batchArchiveWorkspaces(ids, !archived)
        if (props.sameSession()) {
          emit('toast', {
            text: undone ? tr('已撤销批量操作') : studio.lastError || tr('撤销失败'),
            tone: undone ? 'ok' : 'err',
          })
        }
      },
    })
  } finally {
    batchBusy.value = false
  }
}

defineExpose({
  hasActiveEdit: () => Boolean(editingId.value || shareTargetWs.value),
  cancelActiveEdit: () => {
    if (shareTargetWs.value) {
      closeShare()
      return
    }
    cancelRename()
  },
  switchView,
})
</script>

<template>
  <div class="ws-list-pane">
    <!-- Single Flat Toolbar: View Filters + Search + Compact Sort -->
    <div class="ws-toolbar">
      <div class="ws-filter-seg" role="tablist" :aria-label="tr('项目视图')">
        <button
          type="button"
          role="tab"
          class="ws-filter-pill"
          :class="{ active: activeView === 'active' }"
          :aria-selected="activeView === 'active'"
          @click="switchView('active')"
        >
          <span>{{ tr('活跃') }}</span>
          <span v-if="anyRunningActive" class="status-dot running" />
          <span class="ws-filter-cnt">{{ studio.activeWorkspaces.length }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ws-filter-pill"
          :class="{ active: activeView === 'idle' }"
          :aria-selected="activeView === 'idle'"
          @click="switchView('idle')"
        >
          <span>{{ tr('闲置') }}</span>
          <span class="ws-filter-cnt">{{ idleWorkspaces.length }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ws-filter-pill"
          :class="{ active: activeView === 'archived' }"
          :aria-selected="activeView === 'archived'"
          @click="switchView('archived')"
        >
          <span>{{ tr('已归档') }}</span>
          <span class="ws-filter-cnt">{{ studio.archivedWorkspaces.length }}</span>
        </button>
      </div>

      <div class="ws-toolbar-right">
        <div class="ws-search-bar">
          <Search :size="14" class="ws-search-ic" />
          <input
            v-model="searchQuery"
            type="text"
            class="ws-search-input"
            :placeholder="tr('搜索项目或路径…')"
            autocomplete="off"
          />
          <button
            v-if="searchQuery"
            type="button"
            class="ws-search-clear"
            :aria-label="tr('清空搜索')"
            @click="searchQuery = ''"
          >
            <X :size="12.5" />
          </button>
        </div>

        <button
          type="button"
          class="ws-sort-btn"
          :title="tr('切换排序方式（当前：{0}）', [sortLabel])"
          :aria-label="tr('排序方式：{0}', [sortLabel])"
          @click="cycleSort"
        >
          <ArrowUpDown :size="12.5" />
          <span>{{ sortLabel }}</span>
        </button>
      </div>
    </div>

    <!-- Contextual Idle Cleanup Strip (Only shown in Idle view when idle items exist) -->
    <div v-if="activeView === 'idle' && idleWorkspaces.length > 0" class="ws-idle-strip">
      <span class="ws-idle-hint">{{ tr('归档仅隐藏项目，所有磁盘文件与历史对话均安全保留') }}</span>
      <button
        type="button"
        class="btn btn-outline btn-sm ws-idle-pick-btn"
        @click="selectIdleEmpty"
      >
        <Sparkles :size="12.5" />
        <span>
          {{
            trulyEmptyIdleIds.length > 0
              ? tr('勾选无对话 ({0})', [trulyEmptyIdleIds.length])
              : tr('勾选全部闲置 ({0})', [idleWorkspaces.length])
          }}
        </span>
      </button>
    </div>

    <!-- Project List -->
    <div class="ws-list-scroll" :class="{ 'has-dock': selectedIds.length > 0 }">
      <div v-if="displayedList.length > 0" class="ws-group">
        <div
          v-for="w in displayedList"
          :key="w.id"
          class="ws-row"
          :class="{
            selected: selectedIds.includes(w.id),
            current: studio.activeWorkspace?.id === w.id,
            editing: editingId === w.id,
          }"
          @click="onRowClick(w.id)"
        >
          <button
            type="button"
            role="checkbox"
            class="ws-check-btn"
            :class="{
              checked: selectedIds.includes(w.id),
              'selection-active': selectedIds.length > 0,
            }"
            :aria-checked="selectedIds.includes(w.id)"
            :aria-label="tr('选择项目 {0}', [w.name])"
            @click.stop="toggleSelect(w.id, $event)"
          >
            <Check v-if="selectedIds.includes(w.id)" :size="11" />
          </button>

          <span
            class="ws-icon-plinth"
            :class="{
              current: studio.activeWorkspace?.id === w.id,
              archived: Boolean(w.archived),
            }"
          >
            <Archive v-if="w.archived" :size="15" />
            <Folder v-else :size="15" />
            <span
              v-if="(studio.runningCountByWorkspace[w.id] || 0) > 0"
              class="ws-plinth-dot"
            />
          </span>

          <div class="ws-row-body">
            <!-- Inline Rename Mode -->
            <div v-if="editingId === w.id" class="ws-rename-row" @click.stop>
              <input
                :ref="setRenameInputEl"
                v-model="editingName"
                type="text"
                class="ws-rename-input"
                :disabled="renameSaving"
                :aria-label="tr('重命名项目')"
                @keydown.enter="handleEnterKey($event, () => commitRename(w))"
                @keydown.esc.stop.prevent="cancelRename"
              />
              <button
                type="button"
                class="ws-inline-btn ok"
                :disabled="renameSaving || !editingName.trim()"
                :title="tr('保存名称')"
                @click="commitRename(w)"
              >
                <Loader2 v-if="renameSaving" :size="13" class="cb-spin" />
                <Check v-else :size="13" />
              </button>
              <button
                type="button"
                class="ws-inline-btn"
                :disabled="renameSaving"
                :title="tr('取消')"
                @click="cancelRename"
              >
                <X :size="13" />
              </button>
            </div>

            <!-- Standard Line 1 -->
            <div v-else class="ws-row-top">
              <span class="ws-row-name" :title="w.name">{{ w.name }}</span>
              <span v-if="studio.activeWorkspace?.id === w.id" class="ws-tag accent">
                {{ tr('当前') }}
              </span>
              <span
                v-if="(studio.runningCountByWorkspace[w.id] || 0) > 0"
                class="ws-tag warn"
              >
                {{ tr('运行中 {0}', [studio.runningCountByWorkspace[w.id]]) }}
              </span>
            </div>

            <!-- Standard Line 2 -->
            <div class="ws-row-sub">
              <span class="ws-row-path mono" :title="w.path">{{ compactPathOf(w.path) }}</span>
              <span class="ws-sep" aria-hidden="true">·</span>
              <span
                class="ws-row-stat"
                :class="{
                  muted:
                    (studio.threadCountByWorkspace[w.id] || 0) === 0 &&
                    (studio.archivedThreadCountByWorkspace[w.id] || 0) === 0,
                }"
              >
                {{ threadSummaryOf(w) }}
              </span>
              <span class="ws-sep" aria-hidden="true">·</span>
              <span class="ws-row-time">{{ formatShortDate(lastActiveByWorkspace[w.id]) }}</span>
            </div>
          </div>

          <div
            v-if="editingId !== w.id"
            class="ws-row-ops"
            :class="{
              pinned:
                confirmDeleteId === w.id ||
                confirmArchiveId === w.id ||
                busyIds.has(w.id) ||
                shareTargetWs?.id === w.id ||
                studio.ownShares.workspaces[w.id]?.isShared,
            }"
            @click.stop
          >
            <button
              v-if="!w.archived"
              type="button"
              class="ws-share-btn"
              :class="{ shared: studio.ownShares.workspaces[w.id]?.isShared, open: shareTargetWs?.id === w.id }"
              :disabled="!canShareWorkspace(w)"
              :title="shareTooltip(w)"
              :aria-label="tr('共享项目 {0}', [w.name])"
              @click="openShare(w, $event)"
            >
              <Share2 :size="13" />
              <span
                v-if="(studio.ownShares.workspaces[w.id]?.sharedWith?.length || 0) > 0"
                class="ws-share-cnt mono"
              >
                {{ studio.ownShares.workspaces[w.id]?.sharedWith?.length }}
              </span>
            </button>

            <button
              type="button"
              class="ws-act-btn"
              :title="tr('重命名项目')"
              :aria-label="tr('重命名项目 {0}', [w.name])"
              @click="startRename(w)"
            >
              <Pencil :size="13" />
            </button>

            <button
              type="button"
              class="ws-act-pill"
              :class="{
                restore: Boolean(w.archived),
                confirming: confirmArchiveId === w.id,
              }"
              :disabled="busyIds.has(w.id)"
              :title="
                w.archived
                  ? tr('恢复到活跃项目列表')
                  : tr('放入归档（保留所有文件与对话）')
              "
              @click="onClickArchiveToggle(w)"
            >
              <Loader2 v-if="busyIds.has(w.id)" :size="12.5" class="cb-spin" />
              <ArchiveRestore v-else-if="w.archived" :size="12.5" />
              <Archive v-else :size="12.5" />
              <span>
                {{
                  confirmArchiveId === w.id
                    ? tr('运行中·确认归档')
                    : w.archived
                      ? tr('恢复')
                      : tr('归档')
                }}
              </span>
            </button>

            <button
              v-if="studio.projected.workspaces.length > 1"
              type="button"
              class="ws-del-btn"
              :class="{ confirming: confirmDeleteId === w.id }"
              :disabled="busyIds.has(w.id)"
              :title="tr('从列表移除（不删磁盘文件）')"
              :aria-label="
                confirmDeleteId === w.id
                  ? tr('确认移除项目 {0}', [w.name])
                  : tr('移除项目 {0}', [w.name])
              "
              @click="onClickRemove(w)"
            >
              <Trash2 :size="13" />
              <span v-if="confirmDeleteId === w.id">{{ tr('确认移除') }}</span>
            </button>
          </div>
        </div>
      </div>

      <!-- Empty States -->
      <div v-else class="ws-empty">
        <template v-if="searchQuery.trim()">
          <Search :size="20" class="ws-empty-ic" />
          <div class="ws-empty-title">{{ tr('没有找到匹配「{0}」的项目', [searchQuery.trim()]) }}</div>
          <button type="button" class="btn btn-outline btn-sm" @click="searchQuery = ''">
            {{ tr('清空搜索') }}
          </button>
        </template>
        <template v-else-if="activeView === 'idle'">
          <Check :size="20" class="ws-empty-ic ok" />
          <div class="ws-empty-title">{{ tr('所有活跃项目都有对话记录') }}</div>
          <div class="ws-empty-sub">{{ tr('当前没有需要清理的闲置项目') }}</div>
        </template>
        <template v-else-if="activeView === 'archived'">
          <Archive :size="20" class="ws-empty-ic" />
          <div class="ws-empty-title">{{ tr('暂无已归档项目') }}</div>
          <div class="ws-empty-sub">{{ tr('归档仅隐藏项目，所有磁盘文件与历史对话均安全保留') }}</div>
        </template>
        <template v-else>
          <FolderOpen :size="20" class="ws-empty-ic" />
          <div class="ws-empty-title">{{ tr('当前没有活跃项目') }}</div>
          <div class="ws-empty-actions">
            <button type="button" class="btn btn-primary btn-sm" @click="emit('switch-tab', 'create')">
              <FolderPlus :size="13" />
              <span>{{ tr('新建项目') }}</span>
            </button>
            <button type="button" class="btn btn-outline btn-sm" @click="emit('switch-tab', 'mount')">
              <HardDrive :size="13" />
              <span>{{ tr('挂载已有目录') }}</span>
            </button>
          </div>
        </template>
      </div>
    </div>

    <!-- Floating Bulk Selection Dock -->
    <Transition name="ws-dock">
      <div v-if="selectedIds.length > 0" class="ws-bulk-dock">
        <span class="ws-dock-count mono">{{ tr('已选 {0} 项', [selectedIds.length]) }}</span>
        <button type="button" class="ws-dock-link" @click="toggleSelectAllVisible">
          {{ allVisibleSelected ? tr('取消全选') : tr('全选当前') }}
        </button>
        <span class="ws-dock-sep" aria-hidden="true" />
        <button
          v-if="activeView !== 'archived'"
          type="button"
          class="btn btn-primary btn-sm ws-dock-primary"
          :disabled="batchBusy"
          @click="runBatchArchive(true)"
        >
          <Loader2 v-if="batchBusy" :size="12.5" class="cb-spin" />
          <Archive v-else :size="12.5" />
          <span>{{ tr('批量归档') }}</span>
        </button>
        <button
          v-else
          type="button"
          class="btn btn-primary btn-sm ws-dock-primary"
          :disabled="batchBusy"
          @click="runBatchArchive(false)"
        >
          <Loader2 v-if="batchBusy" :size="12.5" class="cb-spin" />
          <ArchiveRestore v-else :size="12.5" />
          <span>{{ tr('批量恢复') }}</span>
        </button>
        <button
          type="button"
          class="ws-dock-close"
          :title="tr('取消选择')"
          :aria-label="tr('取消选择')"
          @click="updateSelection([])"
        >
          <X :size="14" />
        </button>
      </div>
    </Transition>

    <SharePopover
      v-if="shareTargetWs"
      target-type="workspace"
      :target-id="shareTargetWs.id"
      :title="shareTargetWs.name"
      :anchor-el="shareAnchorEl"
      @close="closeShare"
    />
  </div>
</template>

<style scoped>
.ws-list-pane {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.ws-share-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 28px;
  height: 28px;
  padding: 0 6px;
  gap: 3px;
  border-radius: 8px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: transparent;
  transition: background 120ms ease, color 120ms ease;
}
.ws-share-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
  color: var(--accent-color);
}
.ws-share-btn.shared,
.ws-share-btn.open {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}
.ws-share-cnt {
  font-size: 10.5px;
  font-weight: 600;
}

.ws-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 12px 20px 10px;
  flex-shrink: 0;
}

.ws-filter-seg {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  height: 34px;
  padding: 3px;
  border-radius: 11px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  flex-shrink: 0;
}

.ws-filter-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 10px;
  border-radius: 8px;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  transition: background 130ms var(--ease-out), color 130ms var(--ease-out), box-shadow 140ms ease;
}
.ws-filter-pill:hover {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-filter-pill.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 600;
}

.ws-filter-cnt {
  font-family: var(--font-mono);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.85;
}
.ws-filter-pill.active .ws-filter-cnt {
  color: var(--accent-color);
  opacity: 1;
}

.ws-toolbar-right {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

.ws-search-bar {
  flex: 1;
  max-width: 280px;
  min-width: 120px;
  display: flex;
  align-items: center;
  gap: 7px;
  height: 34px;
  padding: 0 10px;
  border-radius: 11px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  transition: border-color 140ms var(--ease-out), box-shadow 140ms var(--ease-out);
}
.ws-search-bar:focus-within {
  border-color: color-mix(in srgb, var(--accent-color) 54%, var(--mon-card-border));
  box-shadow: 0 0 0 2.5px color-mix(in srgb, var(--accent-color) 14%, transparent);
}
.ws-search-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.ws-search-input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  font-size: 12.5px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-search-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.8;
}
.ws-search-clear {
  width: 20px;
  height: 20px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ws-search-clear:hover {
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.ws-sort-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 34px;
  padding: 0 10px;
  border-radius: 11px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  flex-shrink: 0;
  transition: background 130ms var(--ease-out), color 130ms var(--ease-out), border-color 130ms ease;
}
.ws-sort-btn:hover {
  background: var(--mon-card-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  border-color: color-mix(in srgb, var(--accent-color) 32%, var(--mon-card-border));
}

.ws-idle-strip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin: 0 20px 10px;
  padding: 8px 12px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  flex-shrink: 0;
}
.ws-idle-hint {
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.ws-list-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 0 20px 22px;
  -webkit-mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 18px), transparent 100%);
  mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 18px), transparent 100%);
}
.ws-list-scroll.has-dock {
  padding-bottom: 76px;
}

.ws-group {
  border-radius: 15px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  box-shadow: var(--mon-card-shadow);
  overflow: hidden;
}

.ws-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: 11px;
  padding: 10px 14px;
  cursor: pointer;
  transition: background 130ms var(--ease-out);
}
.ws-row + .ws-row::before {
  content: '';
  position: absolute;
  top: 0;
  left: 14px;
  right: 14px;
  height: 1px;
  background: var(--mon-grid-line);
}
.ws-row:hover {
  background: var(--glass-seg-item-hover);
}
.ws-row.selected {
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}
.ws-row.editing {
  cursor: default;
  background: color-mix(in srgb, var(--accent-color) 7%, transparent);
}

.ws-check-btn {
  width: 18px;
  height: 18px;
  border-radius: 50%;
  border: 1.5px solid var(--glass-border-strong);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: #ffffff;
  opacity: 0.42;
  transition: opacity 130ms ease, background 130ms ease, border-color 130ms ease;
}
.ws-row:hover .ws-check-btn,
.ws-check-btn.selection-active,
.ws-check-btn.checked,
.ws-check-btn:focus-visible {
  opacity: 1;
}
.ws-check-btn:hover {
  border-color: var(--accent-color);
}
.ws-check-btn.checked {
  background: var(--accent-solid);
  border-color: var(--accent-solid);
}

.ws-icon-plinth {
  position: relative;
  width: 32px;
  height: 32px;
  border-radius: 9px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.ws-icon-plinth.current {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, var(--mon-subcard-bg));
  border-color: color-mix(in srgb, var(--accent-color) 28%, var(--mon-card-border));
}
.ws-icon-plinth.archived {
  opacity: 0.72;
}
.ws-plinth-dot {
  position: absolute;
  top: -2px;
  right: -2px;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--running-head);
  box-shadow: 0 0 0 2px var(--mon-card-bg), 0 0 6px var(--running-head);
}

.ws-row-body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ws-row-top {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.ws-row-name {
  font-size: var(--ui-font-menu);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  line-height: 1.35;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ws-tag {
  display: inline-flex;
  align-items: center;
  height: 19px;
  padding: 0 7px;
  border-radius: 999px;
  font-size: 10.5px;
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
}
.ws-tag.accent {
  background: color-mix(in srgb, var(--accent-color) 13%, transparent);
  color: var(--accent-color);
}
.ws-tag.warn {
  background: var(--warn-soft);
  color: var(--warn);
}

.ws-row-sub {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-muted, var(--ink-muted));
  white-space: nowrap;
  overflow: hidden;
}
.ws-row-path {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
  flex-shrink: 1;
}
.ws-sep {
  opacity: 0.5;
  flex-shrink: 0;
}
.ws-row-stat {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
}
.ws-row-stat.muted {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ws-row-time {
  flex-shrink: 0;
}

/* Inline Rename */
.ws-rename-row {
  display: flex;
  align-items: center;
  gap: 5px;
}
.ws-rename-input {
  flex: 1;
  min-width: 0;
  height: 28px;
  padding: 0 9px;
  border-radius: 8px;
  border: 1px solid color-mix(in srgb, var(--accent-color) 60%, var(--mon-card-border));
  background: var(--field-focus-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: var(--ui-font-control);
  font-weight: 550;
  outline: none;
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent-color) 14%, transparent);
}
.ws-inline-btn {
  width: 26px;
  height: 26px;
  border-radius: 8px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  flex-shrink: 0;
}
.ws-inline-btn:hover:not(:disabled) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-inline-btn.ok {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 36%, var(--mon-card-border));
}

/* Row trailing actions */
.ws-row-ops {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
  opacity: 0.72;
  transition: opacity 130ms var(--ease-out);
}
.ws-row:hover .ws-row-ops,
.ws-row:focus-within .ws-row-ops,
.ws-row-ops.pinned {
  opacity: 1;
}

.ws-act-btn {
  width: 28px;
  height: 28px;
  border-radius: 999px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 120ms ease, color 120ms ease;
}
.ws-act-btn:hover {
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.ws-act-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 27px;
  padding: 0 10px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 550;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  transition: background 130ms ease, color 130ms ease, border-color 130ms ease;
}
.ws-act-pill:hover:not(:disabled) {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 38%, var(--mon-card-border));
}
.ws-act-pill.restore {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 10%, var(--mon-subcard-bg));
  border-color: color-mix(in srgb, var(--accent-color) 28%, transparent);
}
.ws-act-pill.confirming {
  background: var(--warn);
  border-color: var(--warn);
  color: #ffffff;
}

.ws-del-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 27px;
  padding: 0 7px;
  border-radius: 999px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  font-size: 11.5px;
  font-weight: 550;
  transition: background 130ms var(--ease-out), color 130ms var(--ease-out);
}
.ws-del-btn:hover:not(:disabled) {
  background: var(--danger-soft);
  color: var(--danger);
}
.ws-del-btn.confirming {
  padding: 0 10px;
  background: var(--danger);
  color: #ffffff;
}

/* Empty State */
.ws-empty {
  padding: 46px 20px;
  border-radius: 15px;
  background: var(--mon-subcard-bg);
  border: 1px dashed var(--mon-card-border);
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 9px;
  text-align: center;
}
.ws-empty-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.72;
}
.ws-empty-ic.ok {
  color: var(--success);
  opacity: 1;
}
.ws-empty-title {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.ws-empty-sub {
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ws-empty-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 4px;
}

/* Floating Bulk Action Dock */
.ws-bulk-dock {
  position: absolute;
  left: 50%;
  bottom: 14px;
  transform: translateX(-50%);
  z-index: 10;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: calc(100% - 32px);
  padding: 6px 8px 6px 14px;
  border-radius: 999px;
  background: var(--glass-bg-dialog);
  border: 1px solid var(--glass-border-strong);
  box-shadow: var(--glass-shadow-lg);
}
.ws-dock-count {
  font-size: 12.5px;
  font-weight: 650;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  white-space: nowrap;
}
.ws-dock-link {
  font-size: 12px;
  font-weight: 550;
  color: var(--accent-color);
  padding: 3px 6px;
  border-radius: 999px;
  white-space: nowrap;
}
.ws-dock-link:hover {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}
.ws-dock-sep {
  width: 1px;
  height: 16px;
  background: var(--mon-grid-line);
}
.ws-dock-primary {
  height: 30px;
  border-radius: 999px;
  padding: 0 13px;
}
.ws-dock-close {
  width: 28px;
  height: 28px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ws-dock-close:hover {
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.ws-dock-enter-active,
.ws-dock-leave-active {
  transition: opacity 160ms var(--ease-out), transform 180ms var(--ease-liquid);
}
.ws-dock-enter-from,
.ws-dock-leave-to {
  opacity: 0;
  transform: translate(-50%, 14px);
}

@media (max-width: 680px) {
  .ws-toolbar {
    flex-direction: column;
    align-items: stretch;
    padding: 10px 14px 8px;
    gap: 8px;
  }
  .ws-filter-seg {
    align-self: flex-start;
  }
  .ws-toolbar-right {
    justify-content: space-between;
  }
  .ws-search-bar {
    max-width: none;
  }
  .ws-idle-strip {
    margin: 0 14px 8px;
    flex-direction: column;
    align-items: flex-start;
  }
  .ws-list-scroll {
    padding: 0 14px 20px;
    -webkit-overflow-scrolling: touch;
  }
  .ws-row-ops {
    opacity: 1;
  }
  .ws-check-btn {
    opacity: 0.78;
  }
}
</style>
