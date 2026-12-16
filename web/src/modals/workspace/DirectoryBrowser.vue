<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ArrowUp,
  Check,
  ChevronRight,
  CornerDownRight,
  Folder,
  FolderGit2,
  Loader2,
  Pencil,
  RefreshCw,
  Search,
  X,
} from 'lucide-vue-next'
import { apiGet } from '@/kernel/protocol'
import { handleEnterKey } from '@/utils/imeGuard'
import { cleanPath, type HostDirItem, type WorkspacePathInfo } from './workspacePath'

export type { HostDirItem, WorkspacePathInfo }

const props = defineProps<{
  mode: 'mount' | 'pick-parent'
  initialPath?: string
  selectedPaths?: string[]
  workspacePathMap?: Map<string, WorkspacePathInfo>
  isAdmin: boolean
  defaultProjectRoot?: string
  personalWorkspaceRoot?: string
  hidePresets?: boolean
}>()

const emit = defineEmits<{
  'update:selectedPaths': [paths: string[]]
  'update:currentDir': [path: string]
  'open-workspace': [workspaceId: string]
  'restore-workspace': [workspaceId: string]
  'pick-dir': [path: string]
}>()

const currentBase = ref('')
const parentPath = ref('')
const rootPath = ref('')
const dirs = ref<HostDirItem[]>([])
const loading = ref(false)
const loadErr = ref('')
const filterQuery = ref('')

const editingPath = ref(false)
const pathDraft = ref('')
const pathInputEl = ref<HTMLInputElement | null>(null)

let loadSeq = 0
let disposed = false
onBeforeUnmount(() => {
  disposed = true
})

const selectedSet = computed(() => new Set((props.selectedPaths || []).map((p) => cleanPath(p))))

const showPresets = computed(
  () =>
    !props.hidePresets &&
    props.mode === 'mount' &&
    props.isAdmin &&
    Boolean(props.defaultProjectRoot || props.personalWorkspaceRoot),
)

const filteredDirs = computed(() => {
  const q = filterQuery.value.trim().toLowerCase()
  if (!q) return dirs.value
  return dirs.value.filter(
    (d) => d.name.toLowerCase().includes(q) || d.path.toLowerCase().includes(q),
  )
})

const breadcrumbs = computed(() => {
  const base = cleanPath(currentBase.value)
  if (!base) return []
  const root = cleanPath(rootPath.value)
  if (root && (base === root || base.startsWith(root + '/'))) {
    const out: { label: string; path: string }[] = [{ label: tr('个人工作区'), path: root }]
    const rel = base.slice(root.length).replace(/^\/+/, '')
    if (rel) {
      let acc = root
      for (const seg of rel.split('/').filter(Boolean)) {
        acc = `${acc}/${seg}`
        out.push({ label: seg, path: acc })
      }
    }
    return out
  }

  const parts = base.split('/').filter(Boolean)
  const out: { label: string; path: string }[] = []
  if (base.startsWith('/')) {
    out.push({ label: '/', path: '/' })
  }
  let acc = ''
  for (const seg of parts) {
    acc = acc ? `${acc}/${seg}` : base.startsWith('/') ? `/${seg}` : seg
    out.push({ label: seg, path: acc })
  }
  if (out.length > 5) {
    return [out[0], { label: '…', path: out[out.length - 4].path }, ...out.slice(-3)]
  }
  return out
})

function dirWorkspaceInfo(dirPath: string): WorkspacePathInfo | null {
  return props.workspacePathMap?.get(cleanPath(dirPath)) || null
}

async function browse(targetPath?: string) {
  const seq = ++loadSeq
  loading.value = true
  loadErr.value = ''
  try {
    const q = targetPath ? `?path=${encodeURIComponent(targetPath)}` : ''
    const res = await apiGet<{
      base?: string
      parent?: string
      root?: string
      dirs?: HostDirItem[]
    }>(`/api/query/host-dirs${q}`)
    if (disposed || seq !== loadSeq) return
    currentBase.value = res.base || targetPath || ''
    parentPath.value = res.parent || ''
    rootPath.value = res.root || ''
    dirs.value = res.dirs || []
    filterQuery.value = ''
    emit('update:currentDir', currentBase.value)
  } catch (e: unknown) {
    if (disposed || seq !== loadSeq) return
    loadErr.value = e instanceof Error ? e.message : tr('无法读取该目录')
  } finally {
    if (!disposed && seq === loadSeq) {
      loading.value = false
    }
  }
}

function goUp() {
  if (!parentPath.value || loading.value) return
  void browse(parentPath.value)
}

function startEditPath() {
  pathDraft.value = currentBase.value
  editingPath.value = true
  void nextTick(() => {
    pathInputEl.value?.focus()
    pathInputEl.value?.select()
  })
}

function cancelEditPath() {
  editingPath.value = false
}

function submitEditPath() {
  const next = pathDraft.value.trim()
  editingPath.value = false
  if (!next) return
  void browse(next)
}

function onCrumbsAreaClick(e: MouseEvent) {
  // Clicking blank trailing space in the address bar enters direct path edit mode.
  if (e.target === e.currentTarget) {
    startEditPath()
  }
}

function togglePickDir(dir: HostDirItem) {
  if (props.mode === 'pick-parent') {
    void browse(dir.path)
    return
  }
  const existing = dirWorkspaceInfo(dir.path)
  if (existing && !existing.archived) {
    emit('open-workspace', existing.id)
    return
  }
  if (existing && existing.archived) {
    emit('restore-workspace', existing.id)
    return
  }
  const key = cleanPath(dir.path)
  const prev = props.selectedPaths || []
  if (selectedSet.value.has(key)) {
    emit(
      'update:selectedPaths',
      prev.filter((p) => cleanPath(p) !== key),
    )
  } else {
    emit('update:selectedPaths', [...prev, dir.path])
  }
}

function drillInto(dir: HostDirItem) {
  void browse(dir.path)
}

function pickCurrentAsParent() {
  if (!currentBase.value) return
  emit('pick-dir', currentBase.value)
}

watch(
  () => props.initialPath,
  (next, prev) => {
    if (next && next !== prev && !currentBase.value) {
      void browse(next)
    }
  },
)

onMounted(() => {
  void browse(props.initialPath || undefined)
})

defineExpose({
  browse,
  currentBase,
  editingPath,
  cancelEditPath,
})
</script>

<template>
  <div class="dir-browser" :class="{ compact: mode === 'pick-parent' }">
    <!-- Row 1: Unified Finder-style Breadcrumb + Editable Path Bar -->
    <div class="dir-nav-bar" :class="{ editing: editingPath }">
      <button
        type="button"
        class="dir-nav-btn"
        :disabled="!parentPath || loading"
        :title="tr('返回上一级')"
        :aria-label="tr('返回上一级')"
        @click="goUp"
      >
        <ArrowUp :size="14" />
      </button>

      <div
        v-if="!editingPath"
        class="dir-crumbs"
        :title="tr('点击空白处或编辑按钮输入路径')"
        @click="onCrumbsAreaClick"
        @dblclick="startEditPath"
      >
        <template v-for="(crumb, idx) in breadcrumbs" :key="`${crumb.path}-${idx}`">
          <ChevronRight v-if="idx > 0" :size="11.5" class="dir-crumb-sep" />
          <button
            type="button"
            class="dir-crumb"
            :class="{ current: idx === breadcrumbs.length - 1 }"
            :title="crumb.path"
            @click="browse(crumb.path)"
          >
            {{ crumb.label }}
          </button>
        </template>
      </div>

      <div v-else class="dir-path-edit">
        <input
          ref="pathInputEl"
          v-model="pathDraft"
          type="text"
          class="dir-path-input mono"
          :placeholder="isAdmin ? tr('输入或粘贴目录路径，如 ~/projects') : tr('输入子目录相对路径')"
          @keydown.enter="handleEnterKey($event, submitEditPath)"
          @keydown.esc.stop.prevent="cancelEditPath"
        />
        <button
          type="button"
          class="dir-nav-btn accent"
          :title="tr('前往该路径')"
          :aria-label="tr('前往该路径')"
          @click="submitEditPath"
        >
          <CornerDownRight :size="13.5" />
        </button>
        <button
          type="button"
          class="dir-nav-btn"
          :title="tr('取消')"
          :aria-label="tr('取消')"
          @click="cancelEditPath"
        >
          <X :size="13.5" />
        </button>
      </div>

      <template v-if="!editingPath">
        <button
          type="button"
          class="dir-nav-btn"
          :title="tr('手动输入路径')"
          :aria-label="tr('手动输入路径')"
          @click="startEditPath"
        >
          <Pencil :size="13" />
        </button>
        <button
          type="button"
          class="dir-nav-btn"
          :disabled="loading"
          :title="tr('刷新目录')"
          :aria-label="tr('刷新目录')"
          @click="browse(currentBase || undefined)"
        >
          <RefreshCw :size="13" :class="{ 'cb-spin': loading }" />
        </button>
      </template>
    </div>

    <!-- Row 2: Filter + Inline Quick Roots / Pick Action -->
    <div class="dir-filter-row">
      <div class="dir-filter-box">
        <Search :size="13.5" class="dir-filter-ic" />
        <input
          v-model="filterQuery"
          type="text"
          class="dir-filter-input"
          :placeholder="tr('筛选当前目录…')"
          autocomplete="off"
        />
        <button
          v-if="filterQuery"
          type="button"
          class="dir-filter-clear"
          :aria-label="tr('清空筛选')"
          @click="filterQuery = ''"
        >
          <X :size="12" />
        </button>
      </div>

      <div v-if="showPresets" class="dir-presets">
        <button
          v-if="defaultProjectRoot"
          type="button"
          class="dir-preset-chip"
          :class="{ active: cleanPath(currentBase) === cleanPath(defaultProjectRoot) }"
          @click="browse(defaultProjectRoot)"
        >
          {{ tr('主项目目录') }}
        </button>
        <button
          v-if="personalWorkspaceRoot && cleanPath(personalWorkspaceRoot) !== cleanPath(defaultProjectRoot)"
          type="button"
          class="dir-preset-chip"
          :class="{ active: cleanPath(currentBase) === cleanPath(personalWorkspaceRoot) }"
          @click="browse(personalWorkspaceRoot)"
        >
          {{ tr('个人工作区') }}
        </button>
      </div>

      <button
        v-if="mode === 'pick-parent' && currentBase"
        type="button"
        class="btn btn-primary btn-sm dir-use-btn"
        @click="pickCurrentAsParent"
      >
        <Check :size="12.5" />
        <span>{{ tr('选为存放目录') }}</span>
      </button>
    </div>

    <!-- Inline Error Notice -->
    <div v-if="loadErr" class="dir-err" role="alert">
      <span>{{ loadErr }}</span>
    </div>

    <!-- Generous Scrollable Folder List -->
    <div class="dir-list">
      <div v-if="loading && !dirs.length" class="dir-empty">
        <Loader2 :size="15" class="cb-spin" />
        <span>{{ tr('正在扫描目录…') }}</span>
      </div>
      <div v-else-if="!filteredDirs.length" class="dir-empty">
        <span>
          {{
            filterQuery.trim()
              ? tr('当前目录中没有匹配的文件夹')
              : tr('此目录下没有子文件夹')
          }}
        </span>
      </div>
      <template v-else>
        <div
          v-for="d in filteredDirs"
          :key="d.path"
          class="dir-row"
          :class="{
            selected: mode === 'mount' && selectedSet.has(cleanPath(d.path)),
            mounted: mode === 'mount' && dirWorkspaceInfo(d.path) && !dirWorkspaceInfo(d.path)?.archived,
            archived: mode === 'mount' && Boolean(dirWorkspaceInfo(d.path)?.archived),
          }"
          @click="togglePickDir(d)"
          @dblclick.prevent="drillInto(d)"
        >
          <!-- Fixed-width leading status column keeps every folder icon razor-aligned -->
          <span v-if="mode === 'mount'" class="dir-lead-slot" aria-hidden="true">
            <span
              v-if="dirWorkspaceInfo(d.path)?.archived"
              class="dir-status-mark archived"
              :title="tr('已归档')"
            >
              <Archive :size="11" />
            </span>
            <span
              v-else-if="dirWorkspaceInfo(d.path)"
              class="dir-status-mark mounted"
              :title="tr('已挂载')"
            >
              <Check :size="10.5" />
            </span>
            <span
              v-else
              class="dir-chk"
              :class="{ checked: selectedSet.has(cleanPath(d.path)) }"
            >
              <Check v-if="selectedSet.has(cleanPath(d.path))" :size="10.5" />
            </span>
          </span>

          <FolderGit2 v-if="d.isGit" :size="15.5" class="dir-ic git" />
          <Folder v-else :size="15.5" class="dir-ic" />

          <div class="dir-meta">
            <span class="dir-name" :title="d.path">{{ d.name }}</span>
            <span v-if="d.isGit" class="dir-git-badge">Git</span>
          </div>

          <div class="dir-row-end" @click.stop>
            <template v-if="mode === 'mount' && dirWorkspaceInfo(d.path)">
              <button
                v-if="dirWorkspaceInfo(d.path)?.archived"
                type="button"
                class="dir-status-btn warn"
                @click="emit('restore-workspace', dirWorkspaceInfo(d.path)!.id)"
              >
                <ArchiveRestore :size="11.5" />
                <span>{{ tr('恢复') }}</span>
              </button>
              <button
                v-else
                type="button"
                class="dir-status-btn mounted"
                @click="emit('open-workspace', dirWorkspaceInfo(d.path)!.id)"
              >
                <span>{{ tr('打开') }}</span>
              </button>
            </template>

            <button
              type="button"
              class="dir-drill-btn"
              :title="tr('进入子目录')"
              :aria-label="tr('进入 {0}', [d.name])"
              @click="drillInto(d)"
            >
              <ChevronRight :size="14" />
            </button>
          </div>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.dir-browser {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.dir-browser.compact {
  flex: 0 0 auto;
}

.dir-nav-bar {
  display: flex;
  align-items: center;
  gap: 4px;
  height: 36px;
  padding: 0 5px;
  border-radius: 11px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  flex-shrink: 0;
  transition: border-color 140ms var(--ease-out), box-shadow 140ms var(--ease-out);
}

.dir-nav-bar.editing {
  border-color: color-mix(in srgb, var(--accent-color) 52%, var(--mon-card-border));
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent-color) 13%, transparent);
  background: var(--field-focus-bg);
}

.dir-nav-btn {
  width: 26px;
  height: 26px;
  border-radius: 8px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: background 120ms var(--ease-out), color 120ms var(--ease-out);
}
.dir-nav-btn:hover:not(:disabled) {
  background: var(--mon-card-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.dir-nav-btn.accent {
  color: var(--accent-color);
}

.dir-crumbs {
  flex: 1;
  min-width: 0;
  height: 100%;
  display: flex;
  align-items: center;
  gap: 2px;
  overflow-x: auto;
  scrollbar-width: none;
  padding: 0 2px;
  cursor: text;
}
.dir-crumbs::-webkit-scrollbar {
  display: none;
}
.dir-crumb-sep {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.55;
  flex-shrink: 0;
}
.dir-crumb {
  max-width: 150px;
  padding: 3px 6px;
  border-radius: 6px;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  flex-shrink: 0;
  cursor: pointer;
  transition: background 120ms ease, color 120ms ease;
}
.dir-crumb:hover {
  background: var(--mon-card-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.dir-crumb.current {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 600;
}

.dir-path-edit {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 3px;
}
.dir-path-input {
  flex: 1;
  min-width: 0;
  height: 28px;
  padding: 0 6px;
  border: none;
  background: transparent;
  font-size: 12.5px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  outline: none;
}

.dir-filter-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.dir-filter-box {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 7px;
  height: 32px;
  padding: 0 10px;
  border-radius: 10px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  transition: border-color 130ms var(--ease-out), box-shadow 130ms var(--ease-out);
}
.dir-filter-box:focus-within {
  border-color: color-mix(in srgb, var(--accent-color) 52%, var(--mon-card-border));
  box-shadow: 0 0 0 2.5px color-mix(in srgb, var(--accent-color) 14%, transparent);
}
.dir-filter-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.dir-filter-input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  font-size: 12.5px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.dir-filter-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.8;
}
.dir-filter-clear {
  width: 20px;
  height: 20px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.dir-filter-clear:hover {
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.dir-presets {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
}

.dir-preset-chip {
  height: 32px;
  padding: 0 10px;
  border-radius: 10px;
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  transition: background 130ms var(--ease-out), color 130ms var(--ease-out), border-color 130ms var(--ease-out);
}
.dir-preset-chip:hover {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: var(--mon-card-bg);
}
.dir-preset-chip.active {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 11%, var(--mon-card-bg));
  border-color: color-mix(in srgb, var(--accent-color) 32%, transparent);
  font-weight: 600;
}

.dir-use-btn {
  height: 32px;
  border-radius: 10px;
  padding: 0 11px;
  font-size: 12px;
}

.dir-err {
  font-size: 12px;
  color: var(--danger);
  padding: 7px 10px;
  border-radius: 10px;
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 24%, transparent);
  flex-shrink: 0;
}

.dir-list {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  border-radius: 14px;
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  overflow-y: auto;
}
.dir-browser.compact .dir-list {
  flex: 0 0 auto;
  max-height: 196px;
}

.dir-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 12px;
  cursor: pointer;
  flex-shrink: 0;
  transition: background 120ms var(--ease-out);
}
.dir-row + .dir-row::before {
  content: '';
  position: absolute;
  top: 0;
  left: 12px;
  right: 12px;
  height: 1px;
  background: var(--mon-grid-line);
}
.dir-row:hover {
  background: var(--glass-seg-item-hover);
}
.dir-row.selected {
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}

.dir-lead-slot {
  width: 18px;
  height: 18px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.dir-chk {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  border: 1.5px solid var(--glass-border-strong);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: #ffffff;
  transition: background 120ms ease, border-color 120ms ease;
}
.dir-row:hover .dir-chk {
  border-color: var(--accent-color);
}
.dir-chk.checked {
  background: var(--accent-solid);
  border-color: var(--accent-solid);
}

.dir-status-mark {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.dir-status-mark.mounted {
  background: color-mix(in srgb, var(--accent-color) 15%, transparent);
  color: var(--accent-color);
}
.dir-status-mark.archived {
  background: var(--warn-soft);
  color: var(--warn);
}

.dir-ic {
  flex-shrink: 0;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.82;
}
.dir-ic.git {
  color: var(--accent-color);
  opacity: 1;
}

.dir-meta {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
}
.dir-name {
  font-size: 13px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.dir-row.selected .dir-name {
  font-weight: 600;
}
.dir-git-badge {
  font-family: var(--font-mono);
  font-size: 10px;
  font-weight: 600;
  padding: 1px 5px;
  border-radius: 5px;
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}

.dir-row-end {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
}
.dir-status-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 550;
  transition: background 120ms ease, filter 120ms ease;
}
.dir-status-btn.mounted {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}
.dir-status-btn.warn {
  background: var(--warn-soft);
  color: var(--warn);
}
.dir-status-btn:hover {
  filter: brightness(0.95);
}

.dir-drill-btn {
  width: 24px;
  height: 24px;
  border-radius: 7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 120ms ease, color 120ms ease;
}
.dir-drill-btn:hover {
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.dir-empty {
  padding: 36px 14px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

@media (max-width: 640px) {
  .dir-filter-row {
    flex-wrap: wrap;
  }
  .dir-presets {
    width: 100%;
  }
}
</style>
