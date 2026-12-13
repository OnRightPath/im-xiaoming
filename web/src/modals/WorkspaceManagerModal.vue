<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  Check,
  Folder,
  FolderGit2,
  FolderPlus,
  GitBranch,
  HardDrive,
  Pencil,
  Search,
  Sparkles,
  Trash2,
  X,
} from 'lucide-vue-next'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useModalDialog } from '@/utils/useModalDialog'
import { handleEnterKey } from '@/utils/imeGuard'

const emit = defineEmits<{ close: [] }>()
const auth = useAuthStore()
const studio = useStudioStore()

type TabKind = 'create' | 'mount' | 'manage'
const activeTab = ref<TabKind>(studio.workspaceModalTab || 'create')

// Create new project state
const newNameInput = ref<HTMLInputElement | null>(null)
const newName = ref('')
const parentDir = ref('')
const initGit = ref(true)
const creating = ref(false)
const createErr = ref('')

// Mount existing directory state
const mountName = ref('')
const mountPath = ref('')
const mountSearch = ref('')
const hostDirs = ref<{ name: string; path: string; isGit: boolean }[]>([])
const loadingDirs = ref(false)
const mounting = ref(false)
const mountErr = ref('')

// Archive & manage state
const manageFilter = ref<'active' | 'archived'>('active')
const manageSearch = ref('')
const selectedIds = ref<string[]>([])
const batchBusy = ref(false)

const isAdmin = computed(() => auth.user?.role === 'admin')
const defaultProjectRoot = computed(
  () => String(studio.kernelInfo?.defaultProjectRoot || studio.kernelInfo?.workspaceRoot || ''),
)
const personalWorkspaceRoot = computed(() => String(studio.kernelInfo?.workspaceRoot || ''))

const targetPathPreview = computed(() => {
  const n = newName.value.trim()
  const base = (isAdmin.value ? parentDir.value.trim() || defaultProjectRoot.value : personalWorkspaceRoot.value).replace(/\/+$/, '')
  if (!n) return base ? tr("{0}/<项目名称>", [base]) : tr("<项目名称>")
  return base ? `${base}/${n}` : n
})

const workspacePathMap = computed(() => {
  const map = new Map<string, { id: string; archived: boolean }>()
  for (const w of studio.projected.workspaces) {
    map.set(w.path.replace(/\/+$/, ''), { id: w.id, archived: Boolean(w.archived) })
  }
  return map
})

const filteredHostDirs = computed(() => {
  const q = mountSearch.value.trim().toLowerCase()
  return hostDirs.value.filter(
    (d) => !q || d.name.toLowerCase().includes(q) || d.path.toLowerCase().includes(q),
  )
})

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

const managedList = computed(() => {
  const source = manageFilter.value === 'active' ? studio.activeWorkspaces : studio.archivedWorkspaces
  const q = manageSearch.value.trim().toLowerCase()
  return source.filter((w) => !q || w.name.toLowerCase().includes(q) || w.path.toLowerCase().includes(q))
})

const zombieActiveIds = computed(() =>
  studio.activeWorkspaces
    .filter((w) => w.id !== 'ws-default' && (studio.threadCountByWorkspace[w.id] || 0) === 0)
    .map((w) => w.id),
)

const allVisibleSelected = computed(() => {
  if (!managedList.value.length) return false
  const set = new Set(selectedIds.value)
  return managedList.value.every((w) => set.has(w.id))
})

function formatShortDate(ts?: string) {
  if (!ts) return tr("无对话记录")
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  const diffDays = Math.floor((Date.now() - d.getTime()) / 86400000)
  if (diffDays <= 0) return tr("今天活跃")
  if (diffDays === 1) return tr("昨天活跃")
  if (diffDays < 30) return tr("{0} 天前", [diffDays])
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`
}

async function loadHostDirs() {
  if (!isAdmin.value) return
  loadingDirs.value = true
  try {
    const res = await apiGet<{ base?: string; dirs: { name: string; path: string; isGit: boolean }[] }>('/api/query/host-dirs')
    hostDirs.value = res.dirs || []
    if (!parentDir.value && res.base) {
      parentDir.value = res.base
    }
  } catch {
    hostDirs.value = []
  } finally {
    loadingDirs.value = false
  }
}

const epoch = studio.sessionEpoch
let disposed = false
onBeforeUnmount(() => { disposed = true })

async function submitCreateProject() {
  if (creating.value || mounting.value) return
  const name = newName.value.trim()
  if (!name) {
    createErr.value = tr("请输入项目名称")
    return
  }
  if (name === '.' || name === '..' || /[\\/]/.test(name)) {
    createErr.value = tr("项目名称不能包含斜杠或 ..")
    return
  }
  createErr.value = ''
  creating.value = true
  try {
    const res = await dispatchCommand<any>('workspace.register', {
      name,
      parentDir: isAdmin.value ? parentDir.value.trim() : '',
      createNew: true,
      initGit: initGit.value,
    })
    if (disposed || studio.sessionEpoch !== epoch) return
    if (res.id) {
      await studio.selectWorkspace(res.id)
    }
    emit('close')
  } catch (e: any) {
    createErr.value = e.message || tr("新建项目失败")
  } finally {
    creating.value = false
  }
}

async function mountDirectory(nameOverride?: string, pathOverride?: string) {
  if (creating.value || mounting.value) return
  const name = (nameOverride ?? mountName.value).trim()
  const path = (pathOverride ?? mountPath.value).trim()
  if (!name && !path) {
    mountErr.value = tr("请输入目录路径或从下方选择")
    return
  }
  mountErr.value = ''
  mounting.value = true
  try {
    const res = await dispatchCommand<any>('workspace.register', {
      name,
      path,
      createNew: false,
    })
    if (disposed || studio.sessionEpoch !== epoch) return
    if (res.id) {
      await studio.selectWorkspace(res.id)
    }
    emit('close')
  } catch (e: any) {
    mountErr.value = e.message || tr("挂载目录失败")
  } finally {
    mounting.value = false
  }
}

function toggleSelect(id: string) {
  if (selectedIds.value.includes(id)) {
    selectedIds.value = selectedIds.value.filter((x) => x !== id)
  } else {
    selectedIds.value = [...selectedIds.value, id]
  }
}

function toggleSelectAllVisible() {
  if (allVisibleSelected.value) {
    const visibleSet = new Set(managedList.value.map((w) => w.id))
    selectedIds.value = selectedIds.value.filter((id) => !visibleSet.has(id))
  } else {
    const merged = new Set(selectedIds.value)
    for (const w of managedList.value) merged.add(w.id)
    selectedIds.value = Array.from(merged)
  }
}

function selectZombies() {
  manageFilter.value = 'active'
  selectedIds.value = [...zombieActiveIds.value]
}

async function runBatchArchive(archived: boolean) {
  if (!selectedIds.value.length || batchBusy.value) return
  batchBusy.value = true
  try {
    await studio.batchArchiveWorkspaces(selectedIds.value, archived)
    selectedIds.value = []
  } finally {
    batchBusy.value = false
  }
}

async function renameProject(ws: { id: string; name: string }) {
  const next = window.prompt(tr("重命名工作区显示名称："), ws.name)
  if (!next || !next.trim() || next.trim() === ws.name) return
  await studio.renameWorkspace(ws.id, next.trim())
}

async function removeProject(ws: { id: string; name: string }) {
  if (studio.projected.workspaces.length <= 1) return
  if (!window.confirm(tr("从工作台列表彻底移除「{0}」？（不会删除磁盘文件）", [ws.name]))) return
  selectedIds.value = selectedIds.value.filter((id) => id !== ws.id)
  await studio.deleteWorkspace(ws.id)
}

watch(manageFilter, () => {
  selectedIds.value = []
})

watch(activeTab, (tab) => {
  if (tab === 'create') {
    void nextTick(() => newNameInput.value?.focus())
  } else if (tab === 'mount' && isAdmin.value && !hostDirs.value.length) {
    void loadHostDirs()
  }
})

const dialogEl = ref<HTMLElement | null>(null)
useModalDialog({
  containerRef: dialogEl,
  onDismiss: () => {
    emit('close')
    return true
  },
})

onMounted(() => {
  parentDir.value = defaultProjectRoot.value
  if (isAdmin.value) {
    void loadHostDirs()
  }
  if (activeTab.value === 'create') {
    void nextTick(() => newNameInput.value?.focus())
  }
})
</script>

<template>
  <div class="modal-scrim ws-scrim" @click.self="emit('close')">
    <div ref="dialogEl" class="modal-card ws-modal" role="dialog" aria-modal="true" :aria-label="tr('项目与归档管理')" tabindex="-1">
      <div class="m-head">
        <div class="m-head-title">
          <h3>{{ tr("项目与归档管理") }}</h3>
          <span class="m-head-sub"> {{ tr("活跃") }} {{ studio.activeWorkspaces.length }} {{ tr("· 已归档") }} {{ studio.archivedWorkspaces.length }}
          </span>
        </div>
        <button type="button" class="icon-btn" :aria-label="tr('关闭')" @click="emit('close')">
          <X :size="15" />
        </button>
      </div>

      <div class="tab-bar" role="tablist">
        <button
          type="button"
          role="tab"
          :aria-selected="activeTab === 'create'"
          class="tab-btn"
          :class="{ active: activeTab === 'create' }"
          @click="activeTab = 'create'"
        >
          <FolderPlus :size="13.5" />
          <span>{{ tr("新建项目") }}</span>
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="activeTab === 'mount'"
          class="tab-btn"
          :class="{ active: activeTab === 'mount' }"
          @click="activeTab = 'mount'"
        >
          <HardDrive :size="13.5" />
          <span>{{ tr("挂载已有目录") }}</span>
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="activeTab === 'manage'"
          class="tab-btn"
          :class="{ active: activeTab === 'manage' }"
          @click="activeTab = 'manage'"
        >
          <Archive :size="13.5" />
          <span>{{ tr("归档与管理") }}</span>
          <span v-if="studio.archivedWorkspaces.length" class="tab-badge">
            {{ studio.archivedWorkspaces.length }}
          </span>
        </button>
      </div>

      <!-- TAB 1: Create New Project -->
      <div v-if="activeTab === 'create'" class="m-body">
        <label class="lbl">
          <span>{{ tr("项目名称") }}</span>
          <input
            ref="newNameInput"
            v-model="newName"
            class="field"
            :placeholder="tr('例如：my-new-app 或 论文写作')"
            @keydown.enter="handleEnterKey($event, submitCreateProject)"
          />
        </label>

        <div v-if="isAdmin" class="lbl">
          <div class="lbl-row">
            <span>{{ tr("存放目录") }}</span>
            <div class="preset-row">
              <button
                v-if="defaultProjectRoot"
                type="button"
                class="preset-chip"
                :class="{ active: parentDir === defaultProjectRoot }"
                @click="parentDir = defaultProjectRoot"
              > {{ tr("主项目目录") }} </button>
              <button
                v-if="personalWorkspaceRoot && personalWorkspaceRoot !== defaultProjectRoot"
                type="button"
                class="preset-chip"
                :class="{ active: parentDir === personalWorkspaceRoot }"
                @click="parentDir = personalWorkspaceRoot"
              > {{ tr("个人工作区") }} </button>
            </div>
          </div>
          <input
            v-model="parentDir"
            class="field mono"
            :placeholder="tr('父级绝对路径（默认为主项目目录）')"
            @keydown.enter="handleEnterKey($event, submitCreateProject)"
          />
        </div>

        <div class="path-preview">
          <span class="path-preview-lbl">{{ tr("将自动创建并挂载") }}</span>
          <code class="mono path-preview-val">{{ targetPathPreview }}</code>
        </div>

        <label class="check-row">
          <input v-model="initGit" type="checkbox" />
          <GitBranch :size="13" />
          <span>{{ tr("自动初始化 Git 仓库（支持每轮对话 Diff 与快照回滚）") }}</span>
        </label>

        <div v-if="createErr" class="inline-err">{{ createErr }}</div>
      </div>

      <!-- TAB 2: Mount Existing Directory -->
      <div v-else-if="activeTab === 'mount'" class="m-body">
        <div class="mount-inputs">
          <label class="lbl">
            <span>{{ isAdmin ? tr("目录路径") : tr("工作区子目录") }}</span>
            <input
              v-model="mountPath"
              class="field mono"
              :placeholder="isAdmin ? tr('例如：/path/to/your/project') : tr('相对子目录路径')"
              @keydown.enter="handleEnterKey($event, () => mountDirectory())"
            />
          </label>
          <label class="lbl">
            <span>{{ tr("显示名称（可选）") }}</span>
            <input
              v-model="mountName"
              class="field"
              :placeholder="tr('留空默认使用文件夹名')"
              @keydown.enter="handleEnterKey($event, () => mountDirectory())"
            />
          </label>
        </div>

        <div v-if="mountErr" class="inline-err">{{ mountErr }}</div>

        <div v-if="isAdmin" class="host-section">
          <div class="host-head">
            <span>{{ tr("本机项目目录（") }}{{ filteredHostDirs.length }}）</span>
            <div class="mini-search">
              <Search :size="12" />
              <input v-model="mountSearch" :placeholder="tr('过滤目录…')" />
            </div>
          </div>

          <div v-if="loadingDirs" class="empty-hint">{{ tr("正在扫描目录…") }}</div>
          <div v-else-if="!filteredHostDirs.length" class="empty-hint">{{ tr("未找到匹配的目录") }}</div>
          <div v-else class="host-grid">
            <button
              v-for="d in filteredHostDirs"
              :key="d.path"
              type="button"
              class="host-card"
              @click="mountDirectory(d.name, d.path)"
            >
              <FolderGit2 v-if="d.isGit" :size="14" class="ws-ic" />
              <Folder v-else :size="14" class="ws-ic" />
              <div class="host-card-info">
                <div class="host-card-name">{{ d.name }}</div>
                <div class="host-card-path mono">{{ d.path }}</div>
              </div>
              <span
                v-if="workspacePathMap.get(d.path.replace(/\/+$/, ''))"
                class="host-state-pill"
                :class="{ archived: workspacePathMap.get(d.path.replace(/\/+$/, ''))?.archived }"
              >
                {{ workspacePathMap.get(d.path.replace(/\/+$/, ''))?.archived ? tr("已归档·恢复") : tr("已挂载") }}
              </span>
            </button>
          </div>
        </div>
      </div>

      <!-- TAB 3: Archive & Manage Projects -->
      <div v-else class="m-body manage-body">
        <div class="manage-toolbar">
          <div class="seg-group">
            <button
              type="button"
              class="seg-btn"
              :class="{ active: manageFilter === 'active' }"
              @click="manageFilter = 'active'"
            > {{ tr("活跃项目 (") }}{{ studio.activeWorkspaces.length }})
            </button>
            <button
              type="button"
              class="seg-btn"
              :class="{ active: manageFilter === 'archived' }"
              @click="manageFilter = 'archived'"
            > {{ tr("已归档 (") }}{{ studio.archivedWorkspaces.length }})
            </button>
          </div>

          <div class="mini-search manage-search">
            <Search :size="12" />
            <input v-model="manageSearch" :placeholder="tr('搜索项目名或路径…')" />
          </div>
        </div>

        <div class="batch-bar">
          <button
            type="button"
            class="text-op-btn"
            :disabled="!managedList.length"
            @click="toggleSelectAllVisible"
          >
            {{ allVisibleSelected ? tr("取消全选") : tr("全选当前列表") }}
          </button>

          <button
            v-if="manageFilter === 'active' && zombieActiveIds.length > 0"
            type="button"
            class="text-op-btn accent"
            :title="tr('自动勾选所有 0 对话的僵尸项目（不含个人工作区）')"
            @click="selectZombies"
          >
            <Sparkles :size="12" />
            <span>{{ tr("选中无对话项目 (") }}{{ zombieActiveIds.length }})</span>
          </button>

          <div class="batch-spacer" />

          <button
            v-if="selectedIds.length > 0 && manageFilter === 'active'"
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="batchBusy"
            @click="runBatchArchive(true)"
          >
            <Archive :size="12.5" />
            <span>{{ tr("批量归档 (") }}{{ selectedIds.length }})</span>
          </button>
          <button
            v-if="selectedIds.length > 0 && manageFilter === 'archived'"
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="batchBusy"
            @click="runBatchArchive(false)"
          >
            <ArchiveRestore :size="12.5" />
            <span>{{ tr("批量恢复 (") }}{{ selectedIds.length }})</span>
          </button>
        </div>

        <div class="manage-list">
          <div v-if="!managedList.length" class="empty-hint">
            {{ manageFilter === 'active' ? tr("当前没有活跃项目") : tr("暂无已归档项目") }}
          </div>
          <div
            v-for="w in managedList"
            :key="w.id"
            class="manage-row"
            :class="{ selected: selectedIds.includes(w.id), current: studio.activeWorkspace?.id === w.id }"
            role="checkbox"
            :aria-checked="selectedIds.includes(w.id)"
            tabindex="0"
            @click="toggleSelect(w.id)"
            @keydown.enter.prevent="toggleSelect(w.id)"
            @keydown.space.prevent="toggleSelect(w.id)"
          >
            <span class="chk-box" :class="{ checked: selectedIds.includes(w.id) }">
              <Check v-if="selectedIds.includes(w.id)" :size="11" />
            </span>

            <div class="manage-info">
              <div class="manage-top">
                <span class="manage-name">{{ w.name }}</span>
                <span v-if="studio.activeWorkspace?.id === w.id" class="pill pill-accent tiny-pill">{{ tr("当前") }}</span>
                <span
                  v-if="(studio.runningCountByWorkspace[w.id] || 0) > 0"
                  class="pill pill-warn tiny-pill"
                > {{ tr("运行中") }} {{ studio.runningCountByWorkspace[w.id] }}
                </span>
                <span
                  class="count-tag"
                  :class="{ zero: (studio.threadCountByWorkspace[w.id] || 0) === 0 }"
                >
                  {{ studio.threadCountByWorkspace[w.id] || 0 }} {{ tr("对话") }} </span>
                <span class="time-tag">{{ formatShortDate(lastActiveByWorkspace[w.id]) }}</span>
              </div>
              <div class="manage-path mono">{{ w.path }}</div>
            </div>

            <div class="manage-ops" @click.stop>
              <button
                type="button"
                class="op-pill"
                :title="tr('重命名工作区')"
                @click="renameProject(w)"
              >
                <Pencil :size="12" />
              </button>
              <button
                v-if="!w.archived"
                type="button"
                class="op-pill"
                :title="tr('放入归档（保留所有文件与对话）')"
                @click="studio.setWorkspaceArchived(w.id, true)"
              >
                <Archive :size="12" />
                <span>{{ tr("归档") }}</span>
              </button>
              <button
                v-else
                type="button"
                class="op-pill restore"
                :title="tr('恢复到活跃项目列表')"
                @click="studio.setWorkspaceArchived(w.id, false)"
              >
                <ArchiveRestore :size="12" />
                <span>{{ tr("恢复") }}</span>
              </button>
              <button
                v-if="studio.projected.workspaces.length > 1"
                type="button"
                class="icon-btn del-btn"
                :title="tr('从列表移除（不删磁盘文件）')"
                @click="removeProject(w)"
              >
                <Trash2 :size="12.5" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <div class="m-foot">
        <span class="foot-hint">
          {{
            activeTab === 'create'
              ? tr("新建会在磁盘创建文件夹并立即切换过去")
              : activeTab === 'mount'
                ? tr("挂载已有目录不会修改其中的文件")
                : tr("归档仅隐藏项目，所有磁盘文件与历史对话均安全保留")
          }}
        </span>
        <div class="foot-actions">
          <button type="button" class="btn btn-ghost" @click="emit('close')">
            {{ activeTab === 'manage' ? tr("完成") : tr("取消") }}
          </button>
          <button
            v-if="activeTab === 'create'"
            type="button"
            class="btn btn-primary"
            :disabled="creating || !newName.trim()"
            @click="submitCreateProject"
          >
            <FolderPlus :size="14" />
            <span>{{ creating ? tr("创建中…") : tr("创建并打开项目") }}</span>
          </button>
          <button
            v-else-if="activeTab === 'mount'"
            type="button"
            class="btn btn-primary"
            :disabled="mounting || (!mountPath.trim() && !mountName.trim())"
            @click="mountDirectory()"
          >
            <span>{{ mounting ? tr("挂载中…") : tr("确认挂载") }}</span>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ws-modal {
  max-width: 620px;
}
.m-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 13px 18px;
  background: var(--glass-header-bg);
  border-bottom: 1px solid var(--glass-header-border);
}
.m-head-title {
  display: flex;
  align-items: baseline;
  gap: 10px;
}
.m-head h3 {
  margin: 0;
  font-size: 15px;
}
.m-head-sub {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.tab-bar {
  display: flex;
  gap: 6px;
  padding: 10px 18px 0;
  border-bottom: 1px solid var(--glass-header-border);
  background: var(--glass-header-bg);
}
.tab-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 11px 9px;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  border-bottom: 2px solid transparent;
  transition: color 140ms ease, border-color 140ms ease;
}
.tab-btn:hover {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.tab-btn.active {
  color: var(--accent-color);
  border-bottom-color: var(--accent-color);
  font-weight: 600;
}
.tab-badge {
  font-size: 10.5px;
  padding: 0 6px;
  height: 17px;
  border-radius: 99px;
  display: inline-flex;
  align-items: center;
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.m-body {
  padding: 16px 18px;
  display: flex;
  flex-direction: column;
  gap: 13px;
  overflow-y: auto;
  min-height: 240px;
  max-height: 60vh;
}
.lbl {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.lbl-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.preset-row {
  display: flex;
  gap: 5px;
}
.preset-chip {
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 99px;
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-subtle);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.preset-chip.active,
.preset-chip:hover {
  border-color: color-mix(in srgb, var(--accent-color) 48%, transparent);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}

.path-preview {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 9px 11px;
  border-radius: var(--radius-sm);
  background: var(--glass-bg-subtle);
  border: 1px dashed var(--glass-border-strong);
}
.path-preview-lbl {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.path-preview-val {
  font-size: 12px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  word-break: break-all;
}

.check-row {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  cursor: pointer;
}
.check-row input {
  accent-color: var(--accent-color);
}

.inline-err {
  font-size: 12px;
  color: var(--danger);
  padding: 6px 10px;
  border-radius: var(--radius-xs);
  background: var(--danger-soft);
}

.mount-inputs {
  display: grid;
  grid-template-columns: 1.5fr 1fr;
  gap: 10px;
}
.host-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.host-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.mini-search {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 9px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-subtle);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.mini-search input {
  border: none;
  background: transparent;
  outline: none;
  font-size: 12px;
  width: 140px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.host-grid {
  display: flex;
  flex-direction: column;
  gap: 5px;
  max-height: 260px;
  overflow-y: auto;
}
.host-card {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border);
  background: var(--glass-bg-subtle);
  text-align: left;
  transition: border-color 130ms ease, background 130ms ease;
}
.host-card:hover {
  border-color: color-mix(in srgb, var(--accent-color) 42%, transparent);
  background: var(--glass-bg-elevated);
}
.ws-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.host-card-info {
  flex: 1;
  min-width: 0;
}
.host-card-name {
  font-size: 12.8px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.host-card-path {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.host-state-pill {
  font-size: 10.5px;
  padding: 2px 7px;
  border-radius: 99px;
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
  flex-shrink: 0;
}
.host-state-pill.archived {
  background: var(--warn-soft);
  color: var(--warn);
}

.manage-body {
  gap: 10px;
}
.manage-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.seg-group {
  display: inline-flex;
  padding: 2px;
  border-radius: var(--radius-sm);
  background: var(--glass-bg-subtle);
  border: 1px solid var(--glass-border);
}
.seg-btn {
  height: 26px;
  padding: 0 10px;
  border-radius: calc(var(--radius-sm) - 2px);
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.seg-btn.active {
  background: var(--glass-bg-elevated);
  color: var(--accent-color);
  box-shadow: var(--glass-shadow-sm);
}
.manage-search {
  flex: 1;
  min-width: 150px;
  max-width: 240px;
}
.manage-search input {
  width: 100%;
}

.batch-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  min-height: 28px;
}
.batch-spacer {
  flex: 1;
}
.text-op-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  padding: 3px 8px;
  border-radius: var(--radius-xs);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-bg-subtle);
  border: 1px solid var(--glass-border);
}
.text-op-btn:hover:not(:disabled) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  border-color: var(--glass-border-strong);
}
.text-op-btn.accent {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 32%, transparent);
  background: color-mix(in srgb, var(--accent-color) 8%, transparent);
}

.manage-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  overflow-y: auto;
  max-height: 320px;
  padding-right: 2px;
}
.manage-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border);
  background: var(--glass-bg-subtle);
  cursor: pointer;
  transition: border-color 130ms ease, background 130ms ease;
}
.manage-row:hover {
  border-color: color-mix(in srgb, var(--accent-color) 32%, var(--glass-border));
}
.manage-row.selected {
  border-color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 9%, var(--glass-bg-elevated));
}
.chk-box {
  width: 16px;
  height: 16px;
  border-radius: 4px;
  border: 1.5px solid var(--glass-border-strong);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: #fff;
}
.chk-box.checked {
  background: var(--accent-solid);
  border-color: var(--accent-solid);
}
.manage-info {
  flex: 1;
  min-width: 0;
}
.manage-top {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.manage-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.tiny-pill {
  height: 17px;
  padding: 0 6px;
  font-size: 10px;
}
.count-tag {
  font-size: 11px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.count-tag.zero {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.time-tag {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.manage-path {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  margin-top: 2px;
}
.manage-ops {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}
.op-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 9px;
  border-radius: var(--radius-xs);
  font-size: 11.5px;
  font-weight: 500;
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-pill-bg);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.op-pill:hover {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 42%, transparent);
}
.op-pill.restore {
  color: var(--accent-color);
}
.del-btn:hover {
  color: var(--danger);
}

.empty-hint {
  padding: 24px 8px;
  text-align: center;
  font-size: 12.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.m-foot {
  padding: 11px 18px;
  border-top: 1px solid var(--glass-header-border);
  background: var(--glass-header-bg);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
.foot-hint {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.foot-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

@media (max-width: 640px) {
  .ws-scrim {
    align-items: flex-end;
    padding: 0;
  }
  .ws-modal {
    max-width: 100%;
    max-height: 90dvh;
    border-radius: 20px 20px 0 0;
    border-bottom: none;
  }
  .mount-inputs {
    grid-template-columns: 1fr;
  }
  .m-foot {
    flex-direction: column;
    align-items: stretch;
    padding-bottom: max(14px, var(--safe-bottom));
  }
  .foot-actions {
    justify-content: flex-end;
  }
}
</style>
