<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { CornerDownLeft, Folder, Search, Users, X } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import type { ThreadView, WorkspaceView } from '@/kernel/types'
import { useStudioStore } from '@/stores/studio'
import { useModalDialog } from '@/utils/useModalDialog'
import { isImeComposingEvent } from '@/utils/imeGuard'

const emit = defineEmits<{ (e: 'close'): void }>()
const studio = useStudioStore()

type SearchFilter = 'all' | 'attention' | 'workspaces' | 'archived'

interface ResultItem {
  key: string
  kind: 'thread' | 'workspace'
  section: string
  title: string
  subtitle: string
  badge?: string
  badgeTone?: 'running' | 'review' | 'err' | 'archived'
  time?: string
  thread?: ThreadView
  workspace?: WorkspaceView
}

const query = ref('')
const filter = ref<SearchFilter>('all')
const activeIndex = ref(0)
const inputEl = ref<HTMLInputElement | null>(null)
const listEl = ref<HTMLElement | null>(null)

function workspaceNameOf(wsId?: string) {
  if (!wsId) return tr("默认工作区")
  return studio.workspaceById[wsId]?.name || wsId
}

function findAgent(id?: string) {
  if (!id) return null
  return studio.agents.find((a) => a.id === id) || null
}

function formatShortTime(ts?: string) {
  if (!ts) return ''
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  const now = new Date()
  const diffMin = Math.floor((now.getTime() - d.getTime()) / 60000)
  if (diffMin < 1) return tr("刚刚")
  if (diffMin < 60) return `${diffMin}m`
  if (diffMin < 24 * 60 && d.getDate() === now.getDate()) {
    return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
  }
  return `${d.getMonth() + 1}/${d.getDate()}`
}

function toThreadItem(t: ThreadView, section: string): ResultItem {
  let badge: string | undefined
  let badgeTone: ResultItem['badgeTone']
  if (t.running) {
    badge = tr("运行中")
    badgeTone = 'running'
  } else if (studio.isThreadUnreviewed(t)) {
    const status = t.lastCompletedStatus
    badge = status === 'interrupted' ? tr("已中断") : status === 'cancelled' ? tr("已中止")
      : status === 'error' ? tr("异常") : tr("待验收")
    badgeTone = status === 'error' || status === 'interrupted' ? 'err' : 'review'
  } else if (t.archived) {
    badge = tr("已归档")
    badgeTone = 'archived'
  }
  return {
    key: `th:${t.id}`,
    kind: 'thread',
    section,
    title: t.title || tr("新对话"),
    subtitle: workspaceNameOf(t.workspaceId),
    badge,
    badgeTone,
    time: formatShortTime(t.updatedAt),
    thread: t,
  }
}

function toWorkspaceItem(w: WorkspaceView, section: string): ResultItem {
  const running = studio.runningCountByWorkspace[w.id] || 0
  const unreviewed = studio.unreviewedCountByWorkspace[w.id] || 0
  const count = studio.threadCountByWorkspace[w.id] || 0
  let badge: string | undefined
  let badgeTone: ResultItem['badgeTone']
  if (running > 0) {
    badge = tr("{0} 运行中", [running])
    badgeTone = 'running'
  } else if (unreviewed > 0) {
    badge = tr("{0} 待验收", [unreviewed])
    badgeTone = 'review'
  } else if (w.archived) {
    badge = tr("已归档")
    badgeTone = 'archived'
  }
  return {
    key: `ws:${w.id}`,
    kind: 'workspace',
    section,
    title: w.name,
    subtitle: w.path || tr("{0} 个会话", [count]),
    badge,
    badgeTone,
    time: count > 0 ? tr("{0} 条", [count]) : '',
    workspace: w,
  }
}

const results = computed<ResultItem[]>(() => {
  const q = query.value.trim().toLowerCase()
  const out: ResultItem[] = []

  const allActive = studio.allActiveThreads
  const allArchived = studio.projected.threads
    .filter((t) => Boolean(t.archived))
    .sort((a, b) => new Date(b.updatedAt).getTime() - new Date(a.updatedAt).getTime())

  const matchThread = (t: ThreadView) => {
    if (!q) return true
    const wsName = workspaceNameOf(t.workspaceId).toLowerCase()
    return (t.title || '').toLowerCase().includes(q) || wsName.includes(q)
  }

  const matchWorkspace = (w: WorkspaceView) => {
    if (!q) return true
    return w.name.toLowerCase().includes(q) || (w.path || '').toLowerCase().includes(q)
  }

  if (filter.value === 'workspaces') {
    for (const w of studio.activeWorkspaces) {
      if (matchWorkspace(w)) out.push(toWorkspaceItem(w, tr("工作目录")))
    }
    if (q) {
      for (const w of studio.archivedWorkspaces) {
        if (matchWorkspace(w)) out.push(toWorkspaceItem(w, tr("已归档目录")))
      }
    }
    return out.slice(0, 40)
  }

  if (filter.value === 'archived') {
    for (const t of allArchived) {
      if (matchThread(t)) out.push(toThreadItem(t, tr("已归档会话")))
    }
    return out.slice(0, 40)
  }

  if (filter.value === 'attention') {
    const attn = allActive
      .filter((t) => (t.running || studio.isThreadUnreviewed(t)) && matchThread(t))
      .sort((a, b) => {
        if (a.running !== b.running) return a.running ? -1 : 1
        return new Date(b.updatedAt).getTime() - new Date(a.updatedAt).getTime()
      })
    for (const t of attn) out.push(toThreadItem(t, tr("需要关注")))
    return out.slice(0, 40)
  }

  const attn = allActive.filter((t) => (t.running || studio.isThreadUnreviewed(t)) && matchThread(t))
  const attnIds = new Set(attn.map((t) => t.id))
  for (const t of attn.slice(0, q ? 12 : 4)) {
    out.push(toThreadItem(t, tr("需要关注")))
  }

  const recent = allActive.filter((t) => !attnIds.has(t.id) && matchThread(t))
  for (const t of recent.slice(0, q ? 20 : 6)) {
    out.push(toThreadItem(t, q ? tr("会话") : tr("近期")))
  }

  const wsList = studio.activeWorkspaces.filter(matchWorkspace)
  for (const w of wsList.slice(0, q ? 8 : 4)) {
    out.push(toWorkspaceItem(w, tr("目录")))
  }

  if (q) {
    const arch = allArchived.filter(matchThread)
    for (const t of arch.slice(0, 8)) {
      out.push(toThreadItem(t, tr("已归档")))
    }
  }

  return out
})

const groupedSections = computed(() => {
  const groups: { title: string; items: { item: ResultItem; flatIndex: number }[] }[] = []
  const byTitle = new Map<string, { title: string; items: { item: ResultItem; flatIndex: number }[] }>()
  results.value.forEach((item, flatIndex) => {
    let g = byTitle.get(item.section)
    if (!g) {
      g = { title: item.section, items: [] }
      byTitle.set(item.section, g)
      groups.push(g)
    }
    g.items.push({ item, flatIndex })
  })
  return groups
})

const attentionCount = computed(() =>
  studio.allActiveThreads.filter((t) => t.running || studio.isThreadUnreviewed(t)).length,
)

const archivedCount = computed(() =>
  studio.projected.threads.filter((t) => Boolean(t.archived)).length,
)

watch([query, filter], () => {
  activeIndex.value = 0
})

watch(
  () => results.value.length,
  (len) => {
    if (activeIndex.value >= len) {
      activeIndex.value = Math.max(0, len - 1)
    }
  },
)

function scrollActiveIntoView() {
  void nextTick(() => {
    const el = listEl.value?.querySelector(`[data-idx="${activeIndex.value}"]`) as HTMLElement | null
    el?.scrollIntoView({ block: 'nearest' })
  })
}

function selectItem(item: ResultItem, e?: MouseEvent) {
  if (typeof window !== 'undefined' && ((item.kind === 'thread' && item.thread) || (item.kind === 'workspace' && item.workspace))) {
    const vw = window.innerWidth || 1440
    const vh = window.innerHeight || 900
    let cx = e?.clientX || 0
    let cy = e?.clientY || 0
    if (!cx && !cy) {
      const activeRow = listEl.value?.querySelector(`[data-idx="${activeIndex.value}"]`) as HTMLElement | null
      if (activeRow) {
        const rect = activeRow.getBoundingClientRect()
        cx = rect.left + rect.width * 0.5
        cy = rect.top + rect.height * 0.5
      }
    }
    if (cx > 0 || cy > 0) {
      studio.setThreadSwitchOrigin(cx / vw, cy / vh)
    }
  }
  if (item.kind === 'thread' && item.thread) {
    void studio.jumpToThread(item.thread.id)
    if (studio.isMobile) studio.railOpen = false
  } else if (item.kind === 'workspace' && item.workspace) {
    void studio.setRailFilterWorkspace(item.workspace.id)
    if (!studio.railOpen && !studio.isMobile) studio.railOpen = true
  }
  emit('close')
}

function onKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
    return
  }
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (results.value.length > 0) {
      activeIndex.value = (activeIndex.value + 1) % results.value.length
      scrollActiveIntoView()
    }
    return
  }
  if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (results.value.length > 0) {
      activeIndex.value = (activeIndex.value - 1 + results.value.length) % results.value.length
      scrollActiveIntoView()
    }
    return
  }
  if (e.key === 'Enter') {
    const picked = results.value[activeIndex.value]
    if (picked) {
      e.preventDefault()
      selectItem(picked)
    }
  }
}

function splitHighlight(text: string): { text: string; hit: boolean }[] {
  const q = query.value.trim()
  if (!q) return [{ text, hit: false }]
  const lower = text.toLowerCase()
  const qLower = q.toLowerCase()
  const idx = lower.indexOf(qLower)
  if (idx < 0) return [{ text, hit: false }]
  const parts: { text: string; hit: boolean }[] = []
  if (idx > 0) parts.push({ text: text.slice(0, idx), hit: false })
  parts.push({ text: text.slice(idx, idx + q.length), hit: true })
  if (idx + q.length < text.length) parts.push({ text: text.slice(idx + q.length), hit: false })
  return parts
}

const dialogEl = ref<HTMLElement | null>(null)
useModalDialog({
  containerRef: dialogEl,
  handleEscape: false,
  autoFocus: false,
  onDismiss: () => {
    emit('close')
    return true
  },
})

onMounted(() => {
  void nextTick(() => inputEl.value?.focus())
  document.addEventListener('keydown', onKeydown)
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <div ref="dialogEl" class="search-backdrop" role="dialog" aria-modal="true" :aria-label="tr('全局搜索')" tabindex="-1" @mousedown.self="emit('close')">
    <div class="search-stack">
      <!-- Island 1: Pure Suspended Thin-Crystal Search Capsule -->
      <div class="crystal-island palette-bar">
        <Search :size="19" class="palette-search-ic" />
        <input
          ref="inputEl"
          v-model="query"
          type="text"
          class="palette-input"
          :placeholder="tr('搜索会话或目录…')"
          autocomplete="off"
          spellcheck="false"
        />
        <button
          v-if="query"
          type="button"
          class="palette-clear"
          :title="tr('清空')"
          :aria-label="tr('清空搜索')"
          @click="query = ''; inputEl?.focus()"
        >
          <X :size="15" />
        </button>
      </div>

      <!-- Island 2: Detached Suspended Results Sheet (10px air gap lets blurred stage breathe through) -->
      <div class="crystal-island palette-sheet">
        <div class="palette-filters" role="tablist">
          <button type="button" role="tab" :aria-selected="filter === 'all'" class="filter-link" :class="{ active: filter === 'all' }" @click="filter = 'all'"> {{ tr("全部") }} </button>
          <button
            v-if="attentionCount > 0"
            type="button"
            role="tab"
            :aria-selected="filter === 'attention'"
            class="filter-link"
            :class="{ active: filter === 'attention' }"
            @click="filter = 'attention'"
          > {{ tr("需要关注") }} <span class="link-num">{{ attentionCount }}</span>
          </button>
          <button type="button" role="tab" :aria-selected="filter === 'workspaces'" class="filter-link" :class="{ active: filter === 'workspaces' }" @click="filter = 'workspaces'"> {{ tr("目录") }} </button>
          <button
            v-if="archivedCount > 0"
            type="button"
            role="tab"
            :aria-selected="filter === 'archived'"
            class="filter-link"
            :class="{ active: filter === 'archived' }"
            @click="filter = 'archived'"
          > {{ tr("已归档") }} <span class="link-num">{{ archivedCount }}</span>
          </button>
        </div>

        <div ref="listEl" class="palette-results">
          <template v-if="groupedSections.length > 0">
            <div v-for="sec in groupedSections" :key="sec.title" class="res-group">
              <div class="res-sec-title">{{ sec.title }}</div>
              <button
                v-for="{ item, flatIndex } in sec.items"
                :key="item.key"
                type="button"
                :data-idx="flatIndex"
                class="res-row"
                :class="{ active: flatIndex === activeIndex }"
                @mouseenter="activeIndex = flatIndex"
                @click="selectItem(item, $event)"
              >
                <span class="res-ic">
                  <Folder v-if="item.kind === 'workspace'" :size="15" class="ic-folder" />
                  <Users v-else-if="item.thread?.kind === 'group'" :size="15" class="ic-muted" />
                  <AgentIcon
                    v-else
                    :backend="findAgent(item.thread?.agentId)?.backend || item.thread?.agentId || ''"
                    :name="findAgent(item.thread?.agentId)?.name || item.thread?.agentId || ''"
                    :size="15"
                  />
                </span>

                <div class="res-main">
                  <div class="res-title">
                    <template v-for="(part, idx) in splitHighlight(item.title)" :key="idx">
                      <span v-if="part.hit" class="res-hit">{{ part.text }}</span>
                      <span v-else>{{ part.text }}</span>
                    </template>
                  </div>
                  <div class="res-sub">
                    <template v-for="(part, idx) in splitHighlight(item.subtitle)" :key="idx">
                      <span v-if="part.hit" class="res-hit">{{ part.text }}</span>
                      <span v-else>{{ part.text }}</span>
                    </template>
                  </div>
                </div>

                <span v-if="item.badge" class="res-status" :class="item.badgeTone">{{ item.badge }}</span>
                <span v-else-if="item.time" class="res-time">{{ item.time }}</span>
                <CornerDownLeft v-if="flatIndex === activeIndex" :size="13" class="res-enter" aria-hidden="true" />
              </button>
            </div>
          </template>

          <div v-else class="res-empty"> {{ tr("没有找到「") }}{{ query }}{{ tr("」相关内容") }} </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* Full-viewport luminous blur scrim — dissolves background distractions while keeping crystal clarity */
.search-backdrop {
  position: fixed;
  inset: 0;
  z-index: 90;
  display: flex;
  justify-content: center;
  align-items: flex-start;
  padding: 13vh 16px 24px;
  background: var(--glass-search-backdrop);
  animation: backdropIn 160ms var(--ease-out);
}

@keyframes backdropIn {
  from { opacity: 0; }
  to { opacity: 1; }
}

/* Two-piece split suspension container */
.search-stack {
  width: min(620px, 100%);
  max-height: min(72vh, 560px);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

/* Kyant Refractive Liquid Glass Search Islands */
.crystal-island {
  border: none;
  background: var(--glass-search-island-bg);
  box-shadow: var(--glass-search-island-shadow);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
}

/* Island 1: Pure Floating Search Capsule */
.palette-bar {
  display: flex;
  align-items: center;
  gap: 13px;
  height: 58px;
  padding: 0 20px;
  border-radius: 20px;
  flex-shrink: 0;
  animation: floatIn 170ms var(--ease-out);
}
.palette-search-ic {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.84;
  flex-shrink: 0;
}
.palette-input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  font-family: var(--font-sans);
  font-size: 17px;
  font-weight: 450;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  letter-spacing: -0.012em;
}
.palette-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.78;
}
.palette-clear {
  width: 26px;
  height: 26px;
  border-radius: 99px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 120ms ease, color 120ms ease;
}
.palette-clear:hover {
  background: color-mix(in srgb, var(--glass-tint) 36%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

/* Island 2: Detached Suspended Results Sheet */
.palette-sheet {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  border-radius: 20px;
  overflow: hidden;
  animation: floatIn 200ms var(--ease-out);
}

@keyframes floatIn {
  from {
    transform: translate3d(0, -8px, 0) scale(0.985);
  }
  to {
    transform: translate3d(0, 0, 0) scale(1);
  }
}

.palette-filters {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 12px 18px 6px;
  flex-shrink: 0;
}
.filter-link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 0;
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  background: transparent;
  transition: color 130ms ease;
}
.filter-link:hover {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.filter-link.active {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 620;
}
.link-num {
  font-size: 10.5px;
  opacity: 0.7;
}

.palette-results {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 4px 10px 16px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  -webkit-mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 22px), transparent 100%);
  mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 22px), transparent 100%);
}
.res-group {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.res-sec-title {
  padding: 4px 10px 2px;
  font-size: 10.8px;
  font-weight: 600;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.8;
  letter-spacing: 0.015em;
}
.res-row {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 11px;
  padding: 8px 11px;
  border-radius: 12px;
  text-align: left;
  background: transparent;
  transition: background 120ms ease;
}
.res-row.active {
  background: var(--glass-search-row-active);
}

.res-ic {
  width: 18px;
  height: 18px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.ic-folder {
  color: var(--accent-color);
}
.ic-muted {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.res-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1.5px;
}
.res-title {
  font-size: 13.5px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.res-row.active .res-title {
  font-weight: 600;
}
.res-sub {
  font-size: 11.2px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.86;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.res-hit {
  color: var(--accent-color);
  font-weight: 650;
}

.res-status {
  font-size: 11px;
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
}
.res-status.running {
  color: var(--running-head);
}
.res-status.review {
  color: var(--success);
}
.res-status.err {
  color: var(--danger);
}
.res-status.archived {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.res-time {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.78;
  white-space: nowrap;
  flex-shrink: 0;
}
.res-enter {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.72;
  flex-shrink: 0;
}

.res-empty {
  padding: 36px 16px;
  text-align: center;
  font-size: 13px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

@media (max-width: 768px) {
  .search-backdrop {
    padding: 8vh 10px 16px;
  }
  .palette-bar {
    height: 52px;
    padding: 0 16px;
  }
  .palette-input {
    font-size: 16px;
  }
}
</style>
