<script setup lang="ts">
import { turnStopLabel } from '@/kernel/turnStatus'
import { useUiStore } from '@/stores/uiStore'
import { apiPost } from '@/kernel/protocol'
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { CornerDownLeft, Folder, Keyboard, Search, Users, X } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import type { ThreadView, WorkspaceView } from '@/kernel/types'
import { sharedWsKey } from '@/stores/shareModule'
import { useStudioStore } from '@/stores/studio'
import { formatShortTime } from '@/utils/formatters'
import { useModalDialog } from '@/utils/useModalDialog'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { useStageStore } from '@/stores/stageStore'
import { executeCommand, registeredCommands } from '@/shortcuts/registry'
import { bindings } from '@/shortcuts/bindings'
import { keyLabel } from '@/shortcuts/preferences'

const emit = defineEmits<{ (e: 'close'): void }>()
const studio = useStudioStore()
const ui = useUiStore()
const stage = useStageStore()

type SearchFilter = 'all' | 'attention' | 'workspaces' | 'archived' | 'current'

interface ResultItem {
  key: string
  kind: 'thread' | 'workspace'
  section: string
  title: string
  turnId?: string
  subtitle: string
  badge?: string
  badgeTone?: 'running' | 'review' | 'err' | 'archived'
  time?: string
  thread?: ThreadView
  workspace?: WorkspaceView
}

const query = ref(ui.searchPosition.query)
const filter = ref<SearchFilter>(ui.searchPosition.filter as SearchFilter)
const activeIndex = ref(0)
const inputEl = ref<HTMLInputElement | null>(null)
const listEl = ref<HTMLElement | null>(null)
const commandMode = computed(() => query.value.trimStart().startsWith('>'))
const commandQuery = computed(() => commandMode.value ? query.value.trimStart().slice(1).trim().toLocaleLowerCase() : '')
const scopeTitles: Record<string, string> = {
  global: '工作台', composer: '对话输入框', dialogue: '对话阅读区', selection: '划选工具栏',
  file: '文件编辑器', canvas: '文件画布', note: '批注输入框', scratch: '随记编辑器', board: '分步白板',
}
function commandScopeLabel(id: keyof typeof bindings) {
  return tr(scopeTitles[bindings[id][0]])
}
const commandScopes = computed(() => {
  const scopes = new Set(['global'])
  if (!stage.spokeOpen || stage.companionOpen) scopes.add('composer').add('dialogue')
  if (studio.selectionDraft) scopes.add('selection')
  if (stage.activeSpoke === 'canvas') {
    scopes.add('canvas')
    if (studio.activeFilePath) scopes.add('file')
    if (typeof document !== 'undefined' && document.querySelector('.sym-bar')) scopes.add('note')
  } else if (stage.activeSpoke === 'scratch') scopes.add('scratch')
  else if (stage.activeSpoke === 'whiteboard') scopes.add('board')
  return scopes
})
const commandResults = computed(() => registeredCommands.value
  .filter(command => commandScopes.value.has(command.scope))
  .filter(command => {
    const title = tr(command.title).toLocaleLowerCase()
    const scope = commandScopeLabel(command.id).toLocaleLowerCase()
    return !commandQuery.value || title.includes(commandQuery.value) || command.id.toLocaleLowerCase().includes(commandQuery.value)
      || scope.includes(commandQuery.value)
  }))

interface Hit { threadId: string; turnId: string; snippet: string; semantic: boolean }
interface SearchResponse { hits: Hit[]; available: boolean; partial: boolean }
const exact = ref<Hit[]>([])
const related = ref<Hit[]>([])
const available = ref(false)
const status = ref('')
const busy = ref(false)
let controller: AbortController | undefined
const ranked = computed(() => {
  const hits = new Map<string, Hit & { score: number }>()
  for (const list of [exact.value, related.value]) {
    list.forEach((hit, rank) => {
      const prior = hits.get(hit.threadId)
      hits.set(hit.threadId, { ...(prior ?? hit), score: (prior?.score ?? 0) + 1 / (61 + rank) })
    })
  }
  return hits
})

async function searchBody(semantic: boolean) {
  const q = query.value.trim()
  if (!q || commandMode.value || busy.value || filter.value === 'workspaces') return
  const signal = controller?.signal
  const threads = studio.projected.threads.filter(t => {
    if (filter.value === 'current') return t.id === studio.activeThreadId
    if (filter.value === 'archived') return t.archived
    if (filter.value === 'attention') return !t.archived && (t.running || studio.isThreadUnreviewed(t))
    return true
  }).map(t => t.id)
  busy.value = true
  status.value = semantic ? tr('正在生成向量…') : tr('正在搜索正文…')
  try {
    const data = await apiPost<SearchResponse>('/api/query/search', { q, threads, semantic }, signal)
    if (signal?.aborted) return
    available.value = data.available
    const selected = results.value[activeIndex.value]?.key
    if (semantic) related.value = data.hits
    else exact.value = data.hits
    if (selected && activeIndex.value > 0) activeIndex.value = Math.max(0, results.value.findIndex(r => r.key === selected))
    status.value = data.partial ? tr('仅显示已索引的消息，请在系统管理中查看自动索引设置') : ''
  } catch {
    if (!signal?.aborted) status.value = semantic ? tr('语义搜索不可用，已保留关键词结果') : tr('正文搜索不可用')
  } finally {
    if (!signal?.aborted) busy.value = false
  }
}

watch([query, filter], (_, __, cleanup) => {
  controller = new AbortController()
  exact.value = []
  related.value = []
  status.value = ''
  available.value = busy.value = false
  const timer = setTimeout(() => void searchBody(false), 180)
  cleanup(() => { clearTimeout(timer); controller?.abort() })
})

function isSharedThread(t?: ThreadView) {
  if (!t) return false
  return typeof studio.isOwnThread === 'function' ? !studio.isOwnThread(t) : Boolean(t.ownerUserId)
}

function workspaceNameOf(wsId?: string, t?: ThreadView) {
  if (t && isSharedThread(t)) {
    const owner = t.ownerName || t.ownerUsername || tr('家庭成员')
    const key = t.ownerUserId ? sharedWsKey(t.ownerUserId, t.workspaceId) : ''
    const wsName = t.workspaceName || (key ? studio.sharedWorkspaceByKey?.[key]?.name : '') || ''
    return wsName ? `${owner} · ${wsName}` : tr('由 {0} 共享', [owner])
  }
  if (!wsId) return tr("默认工作区")
  return studio.workspaceById[wsId]?.name || wsId
}

function findAgent(id?: string) {
  if (!id) return null
  return studio.agentById?.get(id) || null
}

function toThreadItem(t: ThreadView, section: string): ResultItem {
  let badge: string | undefined
  let badgeTone: ResultItem['badgeTone']
  if (t.running) {
    badge = tr("运行中")
    badgeTone = 'running'
  } else if (studio.isThreadUnreviewed(t)) {
    const status = t.lastCompletedStatus
    badge = turnStopLabel(status) || tr("待验收")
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
    turnId: ranked.value.get(t.id)?.turnId,
    subtitle: ranked.value.has(t.id)
      ? (ranked.value.get(t.id)?.semantic ? tr('含义相近') + ' · ' : '') + ranked.value.get(t.id)!.snippet
      : workspaceNameOf(t.workspaceId, t),
    badge,
    badgeTone,
    time: formatShortTime(t.updatedAt),
    thread: t,
  }
}

function toWorkspaceItem(w: WorkspaceView, section: string): ResultItem {
  const key = w.key || w.id
  const running = studio.runningCountByWorkspace[key] || 0
  const unreviewed = studio.unreviewedCountByWorkspace[key] || 0
  const count = studio.threadCountByWorkspace[key] || 0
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
  const subtitle = w.ownerUserId
    ? tr('由 {0} 共享', [w.ownerName || w.ownerUsername || tr('家庭成员')])
    : (w.path || tr("{0} 个会话", [count]))
  return {
    key: `ws:${key}`,
    kind: 'workspace',
    section,
    title: w.name,
    subtitle,
    badge,
    badgeTone,
    time: count > 0 ? tr("{0} 条", [count]) : '',
    workspace: w,
  }
}

const results = computed<ResultItem[]>(() => {
  const q = query.value.trim().toLowerCase()
  const out: ResultItem[] = []

  const score = (t: ThreadView) => (t.title?.toLowerCase().includes(q) ? 1 : 0) + (ranked.value.get(t.id)?.score ?? 0)
  const order = (a: ThreadView, b: ThreadView) => score(b) - score(a)
  const allActive = q ? [...studio.allActiveThreads].sort(order) : studio.allActiveThreads
  const allArchived = studio.projected.threads
    .filter((t) => Boolean(t.archived))
    .sort((a, b) => (q && order(a, b)) || new Date(b.updatedAt).getTime() - new Date(a.updatedAt).getTime())

  const matchThread = (t: ThreadView) => {
    if (!q) return true
    const wsName = workspaceNameOf(t.workspaceId, t).toLowerCase()
    return (t.title || '').toLowerCase().includes(q) || wsName.includes(q) || ranked.value.has(t.id)
  }

  const matchWorkspace = (w: WorkspaceView) => {
    if (!q) return true
    return (
      w.name.toLowerCase().includes(q) ||
      (w.path || '').toLowerCase().includes(q) ||
      (w.ownerName || '').toLowerCase().includes(q)
    )
  }

  if (filter.value === 'current') {
    const current = studio.threadById?.get?.(studio.activeThreadId) || studio.projected.threads.find(t => t.id === studio.activeThreadId)
    if (current && matchThread(current)) out.push(toThreadItem(current, tr('当前对话')))
    return out
  }

  if (filter.value === 'workspaces') {
    for (const w of studio.activeWorkspaces) {
      if (matchWorkspace(w)) out.push(toWorkspaceItem(w, tr("工作目录")))
    }
    for (const sw of studio.sharedWorkspaces || []) {
      if (matchWorkspace(sw)) out.push(toWorkspaceItem(sw, tr("与我共享")))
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
  const sharedWsList = (studio.sharedWorkspaces || []).filter(matchWorkspace)
  for (const sw of sharedWsList.slice(0, q ? 6 : 3)) {
    out.push(toWorkspaceItem(sw, tr("与我共享")))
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
  () => commandMode.value ? commandResults.value.length : results.value.length,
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
    const threadId = item.thread.id
    void studio.jumpToThread(threadId).then(async () => {
      if (!item.turnId || !await studio.ensureTurnLoaded(threadId, item.turnId)) return
      await nextTick()
      requestAnimationFrame(() => {
        if (studio.activeThreadId !== threadId) return
        const turn = document.querySelector<HTMLElement>(`[data-turn-id="${CSS.escape(item.turnId!)}"]`)
        turn?.scrollIntoView({ block: 'center' })
        turn?.animate?.([{ outline: '2px solid var(--accent)' }, { outline: '2px solid transparent' }], 1800)
      })
    })
    if (studio.isMobile) studio.railOpen = false
  } else if (item.kind === 'workspace' && item.workspace) {
    void studio.setRailFilterWorkspace(item.workspace.key || item.workspace.id)
    if (!studio.railOpen && !studio.isMobile) studio.railOpen = true
  }
  emit('close')
}

function selectCommand(id: (typeof registeredCommands.value)[number]['id']) {
  if (!executeCommand(id)) return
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
    const length = commandMode.value ? commandResults.value.length : results.value.length
    if (length > 0) {
      activeIndex.value = (activeIndex.value + 1) % length
      scrollActiveIntoView()
    }
    return
  }
  if (e.key === 'ArrowUp') {
    e.preventDefault()
    const length = commandMode.value ? commandResults.value.length : results.value.length
    if (length > 0) {
      activeIndex.value = (activeIndex.value - 1 + length) % length
      scrollActiveIntoView()
    }
    return
  }
  if (e.key === 'Enter' && !(e.target instanceof HTMLButtonElement)) {
    if (commandMode.value) {
      const command = commandResults.value[activeIndex.value]
      if (command) {
        e.preventDefault()
        selectCommand(command.id)
      }
    } else {
      const picked = results.value[activeIndex.value]
      if (!picked) return
      e.preventDefault()
      selectItem(picked)
    }
  }
}

function splitHighlight(text: string): { text: string; hit: boolean }[] {
  const q = query.value.trim()
  if (!q) return [{ text, hit: false }]
  const terms = q.split(/\s+/).map(term => term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  const pattern = new RegExp(terms.join('|'), 'giu')
  const parts: { text: string; hit: boolean }[] = []
  let offset = 0
  for (const match of text.matchAll(pattern)) {
    const index = match.index ?? 0
    if (index > offset) parts.push({ text: text.slice(offset, index), hit: false })
    parts.push({ text: match[0], hit: true })
    offset = index + match[0].length
  }
  if (offset < text.length) parts.push({ text: text.slice(offset), hit: false })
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
  void nextTick(() => {
    inputEl.value?.focus()
    if (listEl.value) listEl.value.scrollTop = ui.searchPosition.top
    activeIndex.value = Math.min(ui.searchPosition.index, Math.max(0, results.value.length - 1))
  })
  document.addEventListener('keydown', onKeydown)
})

onBeforeUnmount(() => {
  ui.searchPosition = { query: query.value, filter: filter.value, index: activeIndex.value, top: listEl.value?.scrollTop || 0 }
  document.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <div ref="dialogEl" class="search-backdrop" role="dialog" aria-modal="true" :aria-label="tr('全局搜索')" tabindex="-1" @mousedown.self="emit('close')">
    <div class="search-stack">
      <!-- Island 1: Pure Suspended Thin-Crystal Search Capsule -->
      <div class="crystal-island palette-bar">
        <Keyboard v-if="commandMode" :size="19" class="palette-search-ic" />
        <Search v-else :size="19" class="palette-search-ic" />
        <input
          ref="inputEl"
          v-model="query"
          type="text"
          class="palette-input"
          :placeholder="commandMode ? tr('搜索命令…') : tr('搜索会话、正文或目录…')"
          maxlength="256"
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
        <div v-if="!commandMode" class="palette-filters" role="tablist">
          <button type="button" role="tab" :aria-selected="filter === 'current'" class="filter-link" :class="{ active: filter === 'current' }" @click="filter = 'current'">{{ tr("当前对话") }}</button>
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

        <div v-if="!commandMode && (available || status)" class="search-status" role="status">
          <button v-if="available" type="button" class="filter-link" :disabled="busy" @click="searchBody(true)">
            {{ tr('语义搜索') }}
          </button>
          {{ status || tr('点击将搜索词发送至百炼，按量计费') }}
        </div>
        <div ref="listEl" class="palette-results">
          <template v-if="commandMode">
            <div v-if="commandResults.length" class="res-group">
              <div class="res-sec-title">{{ tr('命令') }}</div>
              <button
                v-for="(command, index) in commandResults"
                :key="command.id"
                type="button"
                :data-idx="index"
                class="res-row"
                :class="{ active: index === activeIndex }"
                @mouseenter="activeIndex = index"
                @click="selectCommand(command.id)"
              >
                <span class="res-ic"><Keyboard :size="15" /></span>
                <div class="res-main">
                  <div class="res-title">{{ tr(command.title) }}</div>
                  <div class="res-sub">{{ commandScopeLabel(command.id) }}</div>
                </div>
                <span v-if="keyLabel(command.id)" class="res-time mono">{{ keyLabel(command.id) }}</span>
                <CornerDownLeft v-if="index === activeIndex" :size="13" class="res-enter" aria-hidden="true" />
              </button>
            </div>
            <div v-else class="res-empty">{{ tr('没有可用命令') }}</div>
          </template>
          <template v-else-if="groupedSections.length > 0">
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
.search-status { padding: 6px 16px; font-size: 12px; color: var(--ink-2); overflow-wrap: anywhere; }
.search-status button { min-height: 44px; color: var(--accent); }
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
