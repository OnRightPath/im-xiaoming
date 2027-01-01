<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Camera, Check, ChevronDown, GitBranch, GitCommit, RefreshCw, RotateCcw } from 'lucide-vue-next'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import { handleEnterKey } from '@/utils/imeGuard'

const studio = useStudioStore()
const gitStatus = ref<any>(null)
const diffLines = ref<string[]>([])
const changedFiles = ref<string[]>([])
const restoreFiles = ref<string[]>([])
const commitMsg = ref('')
const previewVersion = ref('')
const verifiedSnapshot = ref('')
const busy = ref(false)
const feedback = ref('')
const snapMenuOpen = ref(false)
const snapAnchorEl = ref<HTMLElement | null>(null)

const workspaceId = computed(() => studio.activeWorkspace?.id)
const ownerUserId = computed(() => studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId)
const isThreadOnlyShare = computed(() =>
  Boolean(studio.activeWorkspace?.threadOnlyShare || (studio.activeThread?.shareSource === 'thread' && !studio.activeWorkspaceOwnerUserId)),
)
const threadId = computed(() => (isThreadOnlyShare.value && studio.activeThread?.id ? studio.activeThread.id : undefined))
const isReadOnly = computed(() => Boolean(studio.isActiveCanvasReadOnly))
const selected = computed(() => studio.activeSnapshot?.workspaceId === workspaceId.value ? studio.activeSnapshot : null)
const snapshots = computed(() => {
  const pool = studio.activeSnapshots ?? studio.projected.snapshots
  return pool.filter(s => s.workspaceId === workspaceId.value).reverse()
})

const activeSnapshotLabel = computed(() => {
  const s = selected.value
  if (!s) return tr("当前工作区改动")
  return `${s.label} · ${s.afterOid?.slice(0, 7) || ''}`
})

const DIFF_CHUNK_SIZE = 50
const hasChanges = computed(() => diffLines.value.length > 0 || changedFiles.value.length > 0)
const diffChunks = computed(() => {
  const list = diffLines.value
  const chunks: { start: number; items: string[] }[] = []
  for (let i = 0; i < list.length; i += DIFF_CHUNK_SIZE) {
    chunks.push({ start: i, items: list.slice(i, i + DIFF_CHUNK_SIZE) })
  }
  return chunks
})

function pickSnapshot(id: string) {
  snapMenuOpen.value = false
  studio.activeSnapshot = id ? snapshots.value.find((s) => s.id === id) || null : null
}

let dismissBound = false

function onDocPointerDown(ev: Event) {
  if (snapMenuOpen.value && snapAnchorEl.value && !snapAnchorEl.value.contains(ev.target as Node)) {
    snapMenuOpen.value = false
  }
}

function setDismissListener(active: boolean) {
  if (active === dismissBound || typeof document === 'undefined') return
  dismissBound = active
  if (active) document.addEventListener('pointerdown', onDocPointerDown)
  else document.removeEventListener('pointerdown', onDocPointerDown)
}

watch(snapMenuOpen, (open) => {
  setDismissListener(open)
})

let request: AbortController | undefined
let context = 0

async function refresh() {
  verifiedSnapshot.value = ''
  previewVersion.value = ''
  restoreFiles.value = []
  changedFiles.value = []
  diffLines.value = []
  request?.abort()
  const wsId = workspaceId.value
  if (!wsId) return
  const snap = selected.value
  const threadOnly = isThreadOnlyShare.value
  if (threadOnly && !snap) {
    gitStatus.value = null
    return
  }
  const ctrl = new AbortController()
  request = ctrl
  const owner = ownerUserId.value
  const tid = threadId.value
  const statusQs = new URLSearchParams({ workspaceId: wsId })
  if (owner) statusQs.set('ownerUserId', String(owner))
  const diffQs = new URLSearchParams({ workspaceId: wsId })
  if (owner) diffQs.set('ownerUserId', String(owner))
  if (tid) diffQs.set('threadId', tid)
  const options = { signal: ctrl.signal }
  try {
    const statusUrl = `/api/query/git/status?${statusQs}`
    if (snap) {
      diffQs.set('from', snap.beforeOid)
      diffQs.set('to', snap.afterOid)
    }
    const statusPromise = threadOnly
      ? Promise.resolve({ status: null })
      : apiGet<any>(statusUrl, options)
    const [status, diff] = await Promise.all([
      statusPromise,
      apiGet<any>(`/api/query/git/diff?${diffQs}`, options),
    ])
    if (ctrl.signal.aborted) return
    gitStatus.value = status.status
    previewVersion.value = diff.version || ''
    changedFiles.value = diff.files || []
    if (snap && (snap.beforeOid === snap.afterOid || changedFiles.value.length)) verifiedSnapshot.value = snap.id
    diffLines.value = diff.diff ? String(diff.diff).split('\n') : []
  } catch (e: unknown) {
    if (!ctrl.signal.aborted) feedback.value = extractErrorMessage(e, tr('操作失败'))
  }
}

async function runAction<T = Record<string, unknown>>(
  command: string,
  args: Record<string, unknown>,
  success: (result: T) => string,
) {
  if (isReadOnly.value || busy.value || !workspaceId.value) return
  const version = context
  const owner = ownerUserId.value
  busy.value = true
  try {
    const result = await dispatchCommand<T>(command, {
      workspaceId: workspaceId.value,
      ...(owner ? { ownerUserId: owner } : {}),
      ...args,
    })
    if (version !== context) return
    feedback.value = success(result)
    if (command === 'workspace.snapshot.restore') studio.activeSnapshot = null
    else await refresh()
  } catch (e: unknown) {
    if (version === context) feedback.value = extractErrorMessage(e, tr('操作失败'))
  } finally {
    if (version === context) busy.value = false
  }
}

function captureManual() {
  return runAction('workspace.snapshot.capture', { label: tr("手动检查点") }, () => tr("已保存快照检查点"))
}

function commitAll() {
  const message = commitMsg.value.trim()
  if (!message || selected.value || !previewVersion.value) return
  return runAction('workspace.git.commit', { message, version: previewVersion.value }, (res) => {
    if (commitMsg.value.trim() === message) commitMsg.value = ''
    return tr("已提交 {0}", [res.oid || ''])
  })
}

function rollbackActive() {
  const targetOid = selected.value?.beforeOid
  if (!targetOid || selected.value?.id !== verifiedSnapshot.value) return
  const wholeWorkspace = targetOid === selected.value?.afterOid
  if (wholeWorkspace && !window.confirm(tr("恢复整个工作区？将先备份当前文件，再恢复到所选快照。"))) return
  const files = selected.value?.directoryKey ? [...restoreFiles.value] : undefined
  if (files && !files.length) return
  if (!wholeWorkspace && !window.confirm(tr('确认撤回以下文件在本轮的全部改动？') + '\n' + (files || changedFiles.value).join('\n'))) return
  return runAction('workspace.snapshot.restore', {
    snapshotId: selected.value?.id, targetOid, wholeWorkspace, ...(files ? { files } : {}),
  }, () => files ? tr("已撤回所选文件") : tr("已回滚至 {0}", [targetOid.slice(0, 7)]))
}

function lineClass(line: string) {
  if (line.startsWith('@@')) return 'hunk'
  if (line.startsWith('+') && !line.startsWith('+++')) return 'add'
  if (line.startsWith('-') && !line.startsWith('---')) return 'del'
  return ''
}

watch([workspaceId, ownerUserId, threadId, () => selected.value?.id, () => studio.sessionEpoch], ([ws, owner, , , epoch], previous) => {
  context++
  if (ws !== previous?.[0] || owner !== previous?.[1] || epoch !== previous?.[4]) commitMsg.value = ''
  busy.value = false
  feedback.value = ''
  snapMenuOpen.value = false
  gitStatus.value = null
  diffLines.value = []
  changedFiles.value = []
  void refresh()
}, { immediate: true })
onBeforeUnmount(() => {
  context++
  request?.abort()
  setDismissListener(false)
})
</script>

<template>
  <div class="diff-lens">
    <div class="diff-bar">
      <div class="diff-bar-left">
        <span class="pill branch-pill">
          <GitBranch :size="11.5" />
          <span>{{ gitStatus?.branch || 'workspace' }}</span>
        </span>

        <div ref="snapAnchorEl" class="snap-anchor">
          <button
            type="button"
            class="snap-trigger"
            :class="{ open: snapMenuOpen }"
            @click="snapMenuOpen = !snapMenuOpen"
          >
            <span class="snap-label">{{ activeSnapshotLabel }}</span>
            <ChevronDown :size="12" class="snap-chev" />
          </button>

          <div v-if="snapMenuOpen" class="popover-menu snap-menu">
            <div class="popover-label">{{ tr("检视范围") }}</div>
            <button
              type="button"
              class="popover-item"
              :class="{ selected: !selected }"
              @click="pickSnapshot('')"
            >
              <span class="snap-opt-txt">{{ tr("当前工作区改动") }}</span>
              <Check v-if="!selected" :size="12.5" />
            </button>
            <template v-if="snapshots.length">
              <div class="popover-sep" />
              <div class="popover-label">{{ tr("回合快照") }}</div>
              <div class="snap-scroll">
                <button
                  v-for="s in snapshots"
                  :key="s.id"
                  type="button"
                  class="popover-item"
                  :class="{ selected: selected?.id === s.id }"
                  @click="pickSnapshot(s.id)"
                >
                  <span class="snap-opt-txt">{{ s.label }}</span>
                  <span class="mono snap-oid">{{ s.afterOid?.slice(0, 7) }}</span>
                  <Check v-if="selected?.id === s.id" :size="12.5" />
                </button>
              </div>
            </template>
          </div>
        </div>
      </div>

      <div class="diff-bar-right">
        <span v-if="isReadOnly" class="pill">{{ tr("只读") }}</span>
        <span v-if="feedback" class="feedback-pill">{{ feedback }}</span>
        <button v-if="!isReadOnly" type="button" class="icon-btn" :title="tr('拍摄手动快照')" :disabled="busy" @click="captureManual">
          <Camera :size="13.5" />
        </button>
        <button type="button" class="icon-btn" :title="tr('刷新')" @click="refresh">
          <RefreshCw :size="13.5" />
        </button>
      </div>
    </div>

    <div class="diff-scroll">
      <div class="diff-inner">
        <div v-if="selected" class="snap-banner">
          <span>{{ selected.directoryKey ? selected.label : tr("回合快照") }} <code class="mono">{{ selected.afterOid?.slice(0, 7) }}</code></span>
          <button v-if="!isReadOnly && verifiedSnapshot === selected.id" type="button" class="btn btn-outline btn-sm" :disabled="busy || (!!selected.directoryKey && !restoreFiles.length)" @click="rollbackActive">
            <RotateCcw :size="12" />
            <span>{{ selected.directoryKey ? tr("撤回所选文件") : selected.beforeOid === selected.afterOid ? tr("恢复整个工作区") : tr("撤回本批") }}</span>
          </button>
        </div>

        <div v-if="!selected && hasChanges && !isReadOnly" class="commit-island">
          <input
            v-model="commitMsg"
            class="commit-input"
            :placeholder="tr('输入提交说明，一键提交当前改动…')"
            @keydown.enter="handleEnterKey($event, commitAll)"
          />
          <button type="button" class="btn btn-primary btn-sm" :disabled="!commitMsg.trim() || busy || !previewVersion" @click="commitAll">
            <GitCommit :size="12.5" />
            <span>{{ tr("提交") }}</span>
          </button>
        </div>

        <fieldset v-if="selected?.directoryKey && !isReadOnly" class="restore-files" :disabled="busy">
          <legend>{{ tr("本轮期间的改动可能包含你的手动编辑。只勾选要撤回的文件。") }}</legend>
          <label v-for="file in changedFiles" :key="file" class="mono">
            <input v-model="restoreFiles" type="checkbox" :value="file">
            <bdi>{{ file }}</bdi>
          </label>
        </fieldset>
        <div v-else-if="changedFiles.length" class="file-pills">
          <span v-for="f in changedFiles" :key="f" class="pill mono">{{ f }}</span>
        </div>

        <div v-if="diffLines.length" class="diff-card">
          <div class="diff-view mono">
            <div v-for="chunk in diffChunks" :key="chunk.start" class="diff-chunk">
              <div
                v-for="(line, offset) in chunk.items"
                :key="chunk.start + offset"
                class="diff-line"
                :class="lineClass(line)"
              >
                {{ line }}
              </div>
            </div>
          </div>
        </div>

        <div v-else class="empty-diff-card">
          <div class="empty-diff-title">{{ tr("工作区干净") }}</div>
          <div class="empty-diff-sub">{{ tr("当前没有未提交改动；在对话里改动文件后，变更与回合快照会自动出现在这里。") }}</div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.restore-files { min-width: 0; max-height: 32vh; overflow: auto; border: 1px solid var(--glass-border); }
.restore-files label { display: flex; align-items: center; gap: 8px; min-height: 44px; cursor: pointer; }
.restore-files bdi { white-space: pre-wrap; overflow-wrap: anywhere; }
.diff-lens {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.diff-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 18px 8px;
  background: transparent;
  border-bottom: none;
  flex-shrink: 0;
}
.diff-bar-left,
.diff-bar-right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.branch-pill {
  flex-shrink: 0;
}
.snap-anchor {
  position: relative;
  min-width: 0;
}
.snap-trigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  max-width: 260px;
  padding: 0 9px;
  border-radius: var(--radius-sm);
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: transparent;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.snap-trigger:hover,
.snap-trigger.open {
  background: color-mix(in srgb, var(--glass-tint) 34%, transparent);
}
.snap-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.snap-chev {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
  transition: transform 180ms var(--ease-liquid);
}
.snap-trigger.open .snap-chev {
  transform: rotate(180deg);
}
.snap-menu {
  position: absolute;
  top: calc(100% + 5px);
  left: 0;
  width: 260px;
  z-index: 40;
}
.snap-scroll {
  max-height: 240px;
  overflow-y: auto;
}
.snap-opt-txt {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.snap-oid {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.feedback-pill {
  font-size: 11.5px;
  padding: 2px 9px;
  border-radius: var(--radius-pill);
  background: var(--success-soft);
  color: var(--success);
  white-space: nowrap;
}

.diff-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  -webkit-overflow-scrolling: touch;
  padding: 4px 20px 64px;
}
.diff-inner {
  max-width: 920px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.snap-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 14px;
  border-radius: 14px;
  background: var(--glass-frosted-card-bg);
  border-width: 1px;
  border-style: solid;
  border-color: color-mix(in srgb, var(--accent-color) 34%, var(--glass-rim-border-side));
  box-shadow: var(--glass-shadow-sm);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 12.5px;
}
.commit-island {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px 6px 14px;
  border-radius: 16px;
  background: var(--glass-composer-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-composer-rim-top) var(--glass-composer-rim-side) var(--glass-composer-rim-bottom);
  box-shadow: var(--glass-shadow-sm);
  backdrop-filter: var(--glass-composer-blur);
  -webkit-backdrop-filter: var(--glass-composer-blur);
}
.commit-input {
  flex: 1;
  min-width: 0;
  height: 28px;
  border: none;
  outline: none;
  background: transparent;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 13px;
}
.commit-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.file-pills {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.diff-card {
  border-radius: 16px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  overflow: hidden;
  padding: 10px 0;
}
.diff-chunk {
  content-visibility: auto;
  contain-intrinsic-size: auto 1050px;
}
.diff-view {
  font-size: 12.5px;
  line-height: 1.62;
  overflow-x: auto;
}
.diff-line {
  padding: 0 14px;
  white-space: pre;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.diff-line.hunk {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 8%, transparent);
  padding-top: 2px;
  padding-bottom: 2px;
}
.diff-line.add {
  background: var(--success-soft);
  color: var(--success);
}
.diff-line.del {
  background: var(--danger-soft);
  color: var(--danger);
}
.empty-diff-card {
  max-width: 420px;
  margin: 56px auto 0;
  padding: 18px 22px;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  text-align: center;
}
.empty-diff-title {
  font-size: 14.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  margin-bottom: 5px;
}
.empty-diff-sub {
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

@media (max-width: 768px) {
  .diff-bar {
    flex-wrap: wrap;
    gap: 6px;
    padding: 4px 12px 6px;
  }
  .diff-scroll {
    padding: 4px 10px 40px;
  }
  .commit-input {
    font-size: 16px;
  }
}
</style>
