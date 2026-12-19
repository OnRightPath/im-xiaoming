<script setup lang="ts">
import ScratchEditor from '@/components/ScratchEditor.vue'
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowUpRight, BookmarkPlus, Check, ChevronDown, ChevronRight, Ellipsis, PanelLeft, X } from 'lucide-vue-next'
import { hasMathDelimiters, renderMathText } from '@/kernel/markdown'
import type { ScratchView } from '@/kernel/types'
import { scratchText, useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { useAutoResizeTextarea } from '@/utils/useAutoResizeTextarea'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'

const studio = useStudioStore()
const stage = useStageStore()
const scratch = useScratchStore()

const onlyCurrentWs = ref(false)
const expanded = ref<Record<string, boolean>>({})
const draft = computed({
  get: () => scratch.composerDraft,
  set: (val: string) => {
    scratch.composerDraft = val
  },
})
const inputEl = ref<HTMLTextAreaElement | null>(null)
const editingId = ref('')
const query = ref('')
const menu = ref('')
const keyword = computed(() => query.value.trim().toLocaleLowerCase())

let hold: ReturnType<typeof setTimeout> | undefined
let held = false
function stopHold() {
  clearTimeout(hold)
}
function startHold(event: PointerEvent, id: string) {
  held = false
  stopHold()
  if (event.pointerType !== 'touch') return
  hold = setTimeout(() => {
    menu.value = id
    held = true
  }, 500)
}
function openEditor(event: MouseEvent, id: string) {
  if (held && event.detail) {
    event.stopPropagation()
    held = false
    return
  }
  editingId.value = id
}
let unregisterSaveShortcut: (() => void) | null = null
onBeforeUnmount(() => {
  stopHold()
  unregisterSaveShortcut?.()
})

function sourceName(sc: ScratchView) {
  if (!sc.sourceRef) return ''
  if (sc.sourceKind === 'file') return sc.sourceRef.split('/').pop() || ''
  if (sc.sourceKind === 'thread') return studio.threadById.get(sc.sourceRef)?.title || ''
  return ''
}

async function follow(sc: ScratchView) {
  const epoch = studio.sessionEpoch
  const target = sc.sourceRef
  if (!target) return
  const workspace = sc.workspaceId
  if (workspace && workspace !== studio.activeWorkspaceId) {
    if (!studio.workspaceById[workspace]) return studio.setError(tr('来源不可用'))
    await studio.selectWorkspace(workspace)
    if (epoch !== studio.sessionEpoch || studio.activeWorkspaceId !== workspace) return
  }
  if (sc.sourceKind === 'file') studio.openFile(target)
  else if (sc.sourceKind === 'thread') await studio.selectThread(target)
}

const sections = computed(() => {
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const yesterday = new Date(today)
  yesterday.setDate(today.getDate() - 1)
  const groups = [
    { key: 'today', label: tr('今天'), items: [] as ScratchView[], history: false },
    { key: 'yesterday', label: tr('昨天'), items: [] as ScratchView[], history: false },
    { key: 'older', label: tr('更早'), items: [] as ScratchView[], history: false },
    { key: 'used', label: tr('已使用'), items: [] as ScratchView[], history: true },
    { key: 'archive', label: tr('已归档'), items: [] as ScratchView[], history: true },
  ]
  for (const sc of scratch.allScratches) {
    if (onlyCurrentWs.value && studio.activeWorkspace && sc.workspaceId && sc.workspaceId !== studio.activeWorkspace.id) continue
    if (keyword.value && ![sc.title, sc.content, sourceName(sc)].some(v => v?.toLocaleLowerCase().includes(keyword.value))) continue
    const time = Date.parse(sc.createdAt)
    const index = sc.status === 'archived' ? 4 : sc.status === 'promoted' ? 3
      : time >= today.getTime() ? 0 : time >= yesterday.getTime() ? 1 : 2
    groups[index].items.push(sc)
  }
  return groups.filter(group => group.items.length)
})
const count = computed(() => sections.value.reduce((n, group) => n + (group.history ? 0 : group.items.length), 0))

async function changeStatus(sc: ScratchView) {
  menu.value = ''
  try {
    await scratch.updateScratch(sc.id, { status: sc.status === 'open' ? 'archived' : 'open' })
  } catch { studio.setError(tr('保存失败')) }
}

const { scheduleResize, resetHeight } = useAutoResizeTextarea(inputEl, 160)

watch(draft, (val) => scheduleResize(val))

onMounted(() => {
  const focusId = stage.scratchFocusId
  if (focusId) {
    stage.scratchFocusId = ''
    const group = sections.value.find(section => section.items.some(item => item.id === focusId))
    if (group?.history) expanded.value[group.key] = true
    void nextTick(() => {
      const target = Array.from(document.querySelectorAll<HTMLElement>('.sc-card')).find(card => card.dataset.noteId === focusId)
      target?.querySelector<HTMLButtonElement>('.sc-text')?.focus({ preventScroll: true })
      target?.scrollIntoView?.({ block: 'center' })
    })
  }
  unregisterSaveShortcut = registerCommand('scratch.save', () => { void createItem() }, inputEl.value)
  if (draft.value) {
    void nextTick(() => scheduleResize(draft.value))
  }
})

const saving = ref(false)
async function createItem() {
  const raw = draft.value
  const text = raw.trim()
  if (!text || saving.value) return
  const epoch = studio.sessionEpoch
  saving.value = true
  try {
    await scratch.addScratch({
      title: '',
      content: text,
      sourceKind: 'manual',
    })
    if (studio.sessionEpoch === epoch && draft.value === raw) {
      draft.value = ''
      resetHeight()
    }
  } catch {
    if (studio.sessionEpoch === epoch) studio.setError(tr("保存失败"))
  } finally {
    saving.value = false
  }
}

</script>

<template>
  <section class="live-canvas scratch-stage" @click="menu = ''" @keydown="runLocalShortcut($event, 'scratch')" @keydown.esc="menu = ''">
    <div class="canvas-header">
      <div class="sc-head-left">
        <button v-if="studio.isMobile" type="button" class="icon-btn sc-rail" :aria-label="tr('切换侧边栏')" @click="studio.railOpen = true">
          <PanelLeft :size="17" />
        </button>
        <span class="sc-heading">
          <BookmarkPlus :size="14" class="sc-heading-ic" />
          <span>{{ tr("随记") }}</span>
          <span v-if="count" class="sc-count mono">{{ count }}</span>
        </span>

        <div v-if="studio.activeWorkspace?.id" class="scope-seg" role="tablist" :aria-label="tr('随记范围')">
          <span
            class="scope-slider"
            aria-hidden="true"
            :style="{ transform: `translateX(${onlyCurrentWs ? 100 : 0}%)` }"
          />
          <button
            type="button"
            class="lens-tab scope-btn"
            :class="{ active: !onlyCurrentWs }"
            @click="onlyCurrentWs = false"
          > {{ tr("全部") }} </button>
          <button
            type="button"
            class="lens-tab scope-btn"
            :class="{ active: onlyCurrentWs }"
            @click="onlyCurrentWs = true"
          > {{ tr("当前目录") }} </button>
        </div>
      </div>

      <div class="canvas-ops">
        <button type="button" class="icon-btn" :title="tr('关闭随记')" @click="stage.closeSpoke()">
          <X :size="15" />
        </button>
      </div>
    </div>

    <div class="sc-scroll-wrap">
      <div class="sc-glass-top" aria-hidden="true">
        <span class="veil-blur" />
        <span class="veil-tint" />
      </div>

      <div class="sc-scroll">
        <div class="sc-inner">
          <input v-model="query" type="search" class="sc-search" :placeholder="tr('搜索随记或来源')" :aria-label="tr('搜索随记或来源')" />
          <div v-if="!sections.length" class="sc-empty-card">
            <BookmarkPlus :size="18" />
            <div>
              <div class="sc-empty-title">{{ keyword ? tr('没有匹配的随记') : tr('暂无待处理随记') }}</div>
              <div v-if="!keyword" class="sc-empty-sub">{{ tr('在下方随手记下灵感或待办，不打断当前对话，随时一键带回执行。') }}</div>
            </div>
          </div>
          <section v-for="group in sections" :key="group.key" class="sc-list">
            <button v-if="group.history && !keyword" type="button" class="sc-fold-toggle"
              :aria-expanded="!!expanded[group.key]" @click="expanded[group.key] = !expanded[group.key]">
              <ChevronDown v-if="expanded[group.key]" :size="13" /><ChevronRight v-else :size="13" />
              {{ group.label }} · {{ group.items.length }}
            </button>
            <h3 v-else>{{ group.label }}</h3>
            <template v-if="!group.history || expanded[group.key] || keyword">
              <article v-for="sc in group.items" :key="sc.id" :data-note-id="sc.id" class="sc-card">
                <ScratchEditor v-if="editingId === sc.id || scratch.edits[sc.id]" :item="sc" @done="editingId === sc.id && (editingId = '')" />
                <template v-else>
                  <button type="button" class="sc-text" :title="tr('编辑')"
                    @pointerdown="startHold($event, sc.id)" @pointerup="stopHold" @pointercancel="stopHold"
                    @pointerleave="stopHold" @contextmenu.prevent @click="openEditor($event, sc.id)">
                    <span v-if="sc.title" class="card-title">{{ sc.title }}</span>
                    <span v-if="hasMathDelimiters(sc.content)" class="card-content math-text" v-html="renderMathText(sc.content)" />
                    <span v-else class="card-content">{{ sc.content }}</span>
                  </button>
                  <div class="card-foot">
                    <button v-if="sourceName(sc)" type="button" class="source" @click="follow(sc)">
                      {{ tr('摘自 {0}', [sourceName(sc)]) }}
                    </button>
                    <button v-if="sc.status !== 'archived'" type="button" class="card-primary-act"
                      @click="scratch.promoteToDialogue(sc)">
                      <ArrowUpRight :size="14" />{{ tr('带回对话') }}
                    </button>
                    <button v-else type="button" class="card-primary-act" @click="changeStatus(sc)">{{ tr('恢复') }}</button>
                    <button type="button" class="more" :aria-label="tr('更多操作')" :aria-expanded="menu === sc.id"
                      @click.stop="menu = menu === sc.id ? '' : sc.id"><Ellipsis :size="18" /></button>
                  </div>
                  <div v-if="menu === sc.id" class="options">
                    <button type="button" @click="stage.openSchedule({
                      text: scratchText(sc), source: { kind: 'scratch', ref: sc.id, workspaceId: sc.workspaceId }
                    }, studio.isMobile)">{{ tr('加入日程') }}</button>
                    <button v-if="sc.workspaceId && sc.workspaceId === studio.activeWorkspaceId" type="button"
                      @click="menu = ''; stage.practiceSeed = { workspaceId: sc.workspaceId, threadId: studio.activeThreadId,
                        topic: sc.title, graphDraft: { statement: sc.content, source: tr('随记') + ' · ' + sc.id } }">{{ tr('加入知识图谱') }}</button>
                    <button v-if="sc.status === 'open'" type="button" :disabled="scratch.sending"
                      @click="scratch.promoteToDialogue(sc, true)">{{ tr('立即发送') }}</button>
                    <button v-if="sc.status !== 'archived'" type="button" @click="changeStatus(sc)">
                      {{ sc.status === 'open' ? tr('归档') : tr('移回待处理') }}
                    </button>
                    <button type="button" class="danger" @click="scratch.deleteScratch(sc)">{{ tr('删除') }}</button>
                  </div>
                </template>
              </article>
            </template>
          </section>
        </div>
      </div>

      <!-- Floating Dialogue-Grade Capture Island -->
      <div class="sc-composer-shell">
        <div class="sc-glass-bottom" aria-hidden="true">
          <span class="veil-tint" />
        </div>
        <div class="sc-composer-inner">
          <div class="sc-composer-card">
            <textarea
              ref="inputEl"
              v-model="draft"
              rows="1"
              class="sc-input"
              :placeholder="tr('随手记下一条灵感或待办…')"
            />
            <button
              type="button"
              class="sc-send-btn" :aria-label="tr('存入随记')"
              :class="{ ready: Boolean(draft.trim()) }"
              :disabled="!draft.trim() || saving"
              :title="tr('存入随记')"
              @click="createItem"
            >
              <Check :size="15" :stroke-width="2.2" />
            </button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.scratch-stage {
  position: relative;
  flex: 1;
  min-width: 0;
  height: 100%;
  padding-top: var(--topbar-height);
  display: flex;
  flex-direction: column;
  background: color-mix(in srgb, var(--glass-tint) 10%, transparent);
  border-left: none;
}
.scratch-stage::before {
  content: '';
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: var(--topbar-height);
  background: transparent;
  pointer-events: none;
}
.canvas-header {
  position: relative;
  z-index: 12;
  height: 42px;
  padding: 0 12px 0 14px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  background: transparent;
  border-bottom: none;
  flex-shrink: 0;
}
.sc-head-left {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.sc-heading {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13.5px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: var(--vibrancy-text-etch);
  white-space: nowrap;
}
.sc-heading-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.sc-count {
  font-size: 11px;
  font-weight: 500;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.scope-seg {
  position: relative;
  display: inline-grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: center;
  padding: 2.5px;
  border-radius: var(--radius-pill);
  background: var(--glass-seg-track-bg);
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
}
.scope-slider {
  position: absolute;
  top: 2.5px;
  bottom: 2.5px;
  left: 2.5px;
  width: calc((100% - 5px) / 2);
  border-radius: var(--radius-pill);
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  pointer-events: none;
  z-index: 0;
  transition: transform 220ms var(--ease-liquid);
}
.scope-btn {
  position: relative;
  z-index: 1;
  height: 22px;
  padding: 0 9px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  transition: color 140ms var(--ease-out);
}
.scope-btn:hover:not(.active) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.scope-btn.active {
  color: var(--accent-color);
  font-weight: 600;
}
.canvas-ops {
  display: flex;
  align-items: center;
  gap: 4px;
}

.sc-scroll-wrap {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.sc-glass-top {
  display: none;
}

.sc-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  contain: layout style paint;
  padding: 12px 22px calc(108px + var(--safe-bottom));
}
.sc-inner {
  max-width: 760px;
  width: 100%;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.sc-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.sc-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 14px 16px 12px;
  border-radius: 16px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  transition: border-color 150ms var(--ease-out);
}
.sc-card:hover {
  border-color: color-mix(in srgb, var(--accent-color) 28%, var(--glass-rim-border-side));
}
.card-title {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  line-height: 1.45;
}
.card-content {
  font-size: 13.5px;
  line-height: 1.66;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: pre-wrap;
  word-break: break-word;
}
.card-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 2px;
}
.card-primary-act {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 10px;
  border-radius: var(--radius-pill);
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: color-mix(in srgb, var(--glass-tint) 30%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 68%, transparent);
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), border-color 140ms var(--ease-out);
}
.card-primary-act:hover {
  background: var(--accent-soft);
  border-color: color-mix(in srgb, var(--accent-color) 34%, transparent);
  color: var(--accent-color);
}
.sc-text { display: grid; gap: 6px; text-align: left; overflow-wrap: anywhere; cursor: text; -webkit-touch-callout: none; }
.sc-search {
  width: 100%; padding: 10px 14px; font-size: 16px; color: var(--ink-primary);
  background: var(--glass-frosted-card-bg); border-radius: 14px; border: 1px solid var(--glass-border);
}
h3, .source { font-size: var(--ui-font-sub); font-weight: 500; color: var(--ink-secondary); }
.source { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.source:hover { color: var(--accent-color); }
.card-primary-act { margin-left: auto; flex-shrink: 0; }
.more, .options button { min-height: 36px; min-width: 36px; border-radius: 12px; color: var(--ink-secondary); }
.more { display: grid; place-items: center; }
.options { display: flex; flex-wrap: wrap; justify-content: flex-end; border-top: 1px solid var(--glass-border); }
.options button { padding-inline: 12px; font-size: var(--ui-font-control); }
.options .danger { color: var(--danger); }
.more:hover, .options button:hover { background: var(--bg-hover); }
@media (hover: none) {
  .sc-text { user-select: none; -webkit-user-select: none; }
  .more, .options button, .card-primary-act { min-height: 44px; min-width: 44px; }
}

.sc-empty-card {
  display: flex;
  align-items: center;
  gap: 14px;
  max-width: 420px;
  width: 100%;
  margin: 56px auto 0;
  padding: 16px 20px;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
}
.sc-empty-info {
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.sc-empty-title {
  font-size: 14.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.sc-empty-sub {
  font-size: 12px;
  line-height: 1.5;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.sc-fold-sec {
  margin-top: 6px;
}
.sc-fold-toggle {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 5px 8px;
  border-radius: var(--radius-sm);
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 130ms var(--ease-out), color 130ms var(--ease-out);
}
.sc-fold-toggle:hover {
  background: color-mix(in srgb, var(--glass-tint) 30%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

/* Floating Composer Island (matches Dialogue ComposerBar verbatim) */
.sc-composer-shell {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  pointer-events: none;
  z-index: 14;
}
.sc-glass-bottom {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(46px + var(--safe-bottom));
  pointer-events: none;
  overflow: hidden;
}
.sc-glass-bottom .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
  background: var(--glass-edge-bottom-tint);
  -webkit-mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
  mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
}
.sc-composer-inner {
  position: relative;
  z-index: 2;
  max-width: 804px;
  width: 100%;
  margin: 0 auto;
  padding: 4px 22px calc(16px + var(--safe-bottom));
}
.sc-composer-card {
  pointer-events: auto;
  display: flex;
  align-items: flex-end;
  gap: 8px;
  padding: 10px 12px 10px 16px;
  border-radius: 20px;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-composer-rim-top) var(--glass-composer-rim-side) var(--glass-composer-rim-bottom);
  background: var(--glass-composer-bg);
  background-clip: padding-box;
  box-shadow: var(--glass-composer-shadow);
  backdrop-filter: var(--glass-composer-blur);
  -webkit-backdrop-filter: var(--glass-composer-blur);
  transition: border-color 180ms var(--ease-out), box-shadow 200ms var(--ease-tactile), transform 200ms var(--ease-tactile);
}
.sc-composer-card:focus-within {
  transform: translateY(-1px);
  border-color: color-mix(in srgb, var(--accent-color) 46%, var(--glass-composer-rim-side));
  box-shadow: var(--glass-composer-shadow-focus);
}
.sc-input {
  flex: 1;
  min-height: 26px;
  max-height: 160px;
  border: none;
  outline: none;
  resize: none;
  background: transparent;
  font-size: 14px;
  line-height: 1.56;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.sc-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.sc-send-btn {
  width: 28px;
  height: 28px;
  border-radius: var(--radius-pill);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  background: color-mix(in srgb, var(--ink-muted) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 150ms var(--ease-out), color 150ms var(--ease-out), filter 150ms var(--ease-out);
}
.sc-send-btn.ready {
  background: linear-gradient(180deg, color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%, var(--accent-solid) 100%);
  border-color: var(--accent-solid-border);
  color: #ffffff;
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 2px 8px -2px color-mix(in srgb, var(--accent-solid) 50%, transparent);
}
.sc-send-btn.ready:hover:not(:disabled) {
  filter: brightness(1.06);
}

@media (max-width: 768px) {
  .sc-rail { flex-shrink: 0; }
  .sc-heading-ic { display: none; }
  .scratch-stage::before {
    display: none;
  }
  .scratch-stage {
    position: fixed;
    inset: 0;
    z-index: 45;
    padding-top: 0;
    background-color: var(--glass-ambient-base);
    background-image: var(--glass-stage-reflection), var(--glass-ambient);
  }
  .canvas-header {
    height: calc(var(--topbar-height) + var(--safe-top));
    padding: var(--safe-top) max(10px, var(--safe-right)) 0 max(10px, var(--safe-left));
  }
}
@media (max-width: 768px) {
  .sc-scroll {
    padding: 10px 12px calc(96px + var(--safe-bottom));
  }
  .sc-composer-inner {
    padding: 4px max(10px, var(--safe-right)) max(10px, var(--safe-bottom)) max(10px, var(--safe-left));
  }
  .sc-input {
    font-size: 16px;
  }
}
</style>
