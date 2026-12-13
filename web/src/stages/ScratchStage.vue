<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ArrowUp,
  ArrowUpRight,
  BookmarkPlus,
  Check,
  ChevronDown,
  ChevronRight,
  PanelLeft,
  Pencil,
  Send,
  Trash2,
  X,
} from 'lucide-vue-next'
import { hasMathDelimiters, renderMathText } from '@/kernel/markdown'
import type { ScratchView } from '@/kernel/types'
import { useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { isCoarsePointer, useAutoResizeTextarea } from '@/utils/useAutoResizeTextarea'

const studio = useStudioStore()
const stage = useStageStore()
const scratch = useScratchStore()

const onlyCurrentWs = ref(false)
const showPromoted = ref(false)
const showArchived = ref(false)
const draft = computed({
  get: () => scratch.composerDraft,
  set: (val: string) => {
    scratch.composerDraft = val
  },
})
const inputEl = ref<HTMLTextAreaElement | null>(null)
const editingId = ref('')
const editTitle = ref('')
const editContent = ref('')

function filterByWs(list: ScratchView[]): ScratchView[] {
  if (!onlyCurrentWs.value || !studio.activeWorkspace?.id) return list
  return list.filter((s) => !s.workspaceId || s.workspaceId === studio.activeWorkspace?.id)
}

const openItems = computed(() => filterByWs(scratch.openScratches))
const promotedItems = computed(() => filterByWs(scratch.promotedScratches))
const archivedItems = computed(() => filterByWs(scratch.archivedScratches))

const { scheduleResize, resetHeight } = useAutoResizeTextarea(inputEl, 160)

watch(draft, (val) => scheduleResize(val))

onMounted(() => {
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

function onInputKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Enter' && !e.shiftKey) {
    if (isCoarsePointer()) return
    e.preventDefault()
    void createItem()
  }
}

function startEdit(sc: ScratchView) {
  editingId.value = sc.id
  editTitle.value = sc.title || ''
  editContent.value = sc.content
}

async function saveEdit(id: string) {
  const content = editContent.value.trim()
  const title = editTitle.value.trim()
  if (!content && !title) return
  await scratch.updateScratch(id, { title, content })
  if (id === editingId.value && editContent.value.trim() === content && editTitle.value.trim() === title) {
    editingId.value = ''
  }
}
</script>

<template>
  <section class="live-canvas scratch-stage">
    <div class="canvas-header">
      <div class="sc-head-left">
        <button v-if="studio.isMobile" type="button" class="icon-btn sc-rail" :aria-label="tr('切换侧边栏')" @click="studio.railOpen = true">
          <PanelLeft :size="17" />
        </button>
        <span class="sc-heading">
          <BookmarkPlus :size="14" class="sc-heading-ic" />
          <span>{{ tr("灵感草稿") }}</span>
          <span v-if="openItems.length" class="sc-count mono">{{ openItems.length }}</span>
        </span>

        <div v-if="studio.activeWorkspace?.id" class="scope-seg" role="tablist" :aria-label="tr('草稿范围')">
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
        <button type="button" class="icon-btn" :title="tr('关闭画布')" @click="stage.closeSpoke()">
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
          <div v-if="openItems.length" class="sc-list">
            <article v-for="sc in openItems" :key="sc.id" class="sc-card">
              <template v-if="editingId === sc.id">
                <input v-model="editTitle" class="sc-edit-title" :placeholder="tr('标题（可选）…')" />
                <textarea v-model="editContent" class="sc-edit-body" rows="3" />
                <div class="sc-edit-ops">
                  <button type="button" class="btn btn-primary btn-sm" @click="saveEdit(sc.id)">
                    <Check :size="12" />
                    <span>{{ tr("保存") }}</span>
                  </button>
                  <button type="button" class="btn btn-ghost btn-sm" @click="editingId = ''">{{ tr("取消") }}</button>
                </div>
              </template>

              <template v-else>
                <div v-if="sc.title" class="card-title">{{ sc.title }}</div>
                <div v-if="hasMathDelimiters(sc.content)" class="card-content math-text" v-html="renderMathText(sc.content)" />
                <div v-else class="card-content">{{ sc.content }}</div>
                <div class="card-foot">
                  <button
                    type="button"
                    class="card-primary-act"
                    :title="tr('引用进对话输入框')"
                    @click="scratch.promoteToDialogue(sc, false)"
                  >
                    <ArrowUpRight :size="12.5" />
                    <span>{{ tr("带回对话") }}</span>
                  </button>

                  <div class="card-quiet-ops">
                    <button
                      type="button"
                      class="mini-op"
                      :title="tr('立刻作为新消息发送给 Agent')"
                      @click="scratch.promoteToDialogue(sc, true)"
                    >
                      <Send :size="12" />
                    </button>
                    <button type="button" class="mini-op" :title="tr('编辑')" @click="startEdit(sc)">
                      <Pencil :size="12" />
                    </button>
                    <button
                      type="button"
                      class="mini-op"
                      :title="tr('归档')"
                      @click="scratch.updateScratch(sc.id, { status: 'archived' })"
                    >
                      <Archive :size="12" />
                    </button>
                    <button type="button" class="mini-op danger" :title="tr('删除')" @click="scratch.deleteScratch(sc.id)">
                      <Trash2 :size="12" />
                    </button>
                  </div>
                </div>
              </template>
            </article>
          </div>

          <div v-else class="sc-empty-card">
            <div class="sc-empty-icon">
              <BookmarkPlus :size="18" />
            </div>
            <div class="sc-empty-info">
              <div class="sc-empty-title">{{ tr("暂无待处理草稿") }}</div>
              <div class="sc-empty-sub">{{ tr("在下方随手记下灵感或待办，不打断当前对话，随时一键带回执行。") }}</div>
            </div>
          </div>

          <!-- Quiet Collapsible History Sections (matches LeftRail archived disclosure) -->
          <div v-if="promotedItems.length" class="sc-fold-sec">
            <button type="button" class="sc-fold-toggle" @click="showPromoted = !showPromoted">
              <ChevronDown v-if="showPromoted" :size="12.5" />
              <ChevronRight v-else :size="12.5" />
              <span>{{ tr("已转执行 (") }}{{ promotedItems.length }})</span>
            </button>
            <div v-if="showPromoted" class="sc-list muted-list">
              <article v-for="sc in promotedItems" :key="sc.id" class="sc-card compact-card">
                <div v-if="sc.title" class="card-title">{{ sc.title }}</div>
                <div v-if="hasMathDelimiters(sc.content)" class="card-content math-text" v-html="renderMathText(sc.content)" />
                <div v-else class="card-content">{{ sc.content }}</div>
                <div class="card-foot">
                  <button
                    type="button"
                    class="card-primary-act"
                    @click="scratch.promoteToDialogue(sc, false)"
                  >
                    <ArrowUpRight :size="12" />
                    <span>{{ tr("再次带回") }}</span>
                  </button>
                  <div class="card-quiet-ops">
                    <button
                      type="button"
                      class="mini-op"
                      :title="tr('移回待处理')"
                      @click="scratch.updateScratch(sc.id, { status: 'open' })"
                    >
                      <ArchiveRestore :size="12" />
                    </button>
                    <button type="button" class="mini-op danger" :title="tr('删除')" @click="scratch.deleteScratch(sc.id)">
                      <Trash2 :size="12" />
                    </button>
                  </div>
                </div>
              </article>
            </div>
          </div>

          <div v-if="archivedItems.length" class="sc-fold-sec">
            <button type="button" class="sc-fold-toggle" @click="showArchived = !showArchived">
              <ChevronDown v-if="showArchived" :size="12.5" />
              <ChevronRight v-else :size="12.5" />
              <span>{{ tr("已归档 (") }}{{ archivedItems.length }})</span>
            </button>
            <div v-if="showArchived" class="sc-list muted-list">
              <article v-for="sc in archivedItems" :key="sc.id" class="sc-card compact-card">
                <div v-if="sc.title" class="card-title">{{ sc.title }}</div>
                <div v-if="hasMathDelimiters(sc.content)" class="card-content math-text" v-html="renderMathText(sc.content)" />
                <div v-else class="card-content">{{ sc.content }}</div>
                <div class="card-foot">
                  <button
                    type="button"
                    class="card-primary-act"
                    @click="scratch.updateScratch(sc.id, { status: 'open' })"
                  >
                    <ArchiveRestore :size="12" />
                    <span>{{ tr("恢复") }}</span>
                  </button>
                  <div class="card-quiet-ops">
                    <button type="button" class="mini-op danger" :title="tr('删除')" @click="scratch.deleteScratch(sc.id)">
                      <Trash2 :size="12" />
                    </button>
                  </div>
                </div>
              </article>
            </div>
          </div>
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
              @keydown="onInputKeydown"
            />
            <button
              type="button"
              class="sc-send-btn"
              :class="{ ready: Boolean(draft.trim()) }"
              :disabled="!draft.trim() || saving"
              :title="tr('存入灵感草稿 (Enter)')"
              @click="createItem"
            >
              <ArrowUp :size="15" :stroke-width="2.2" />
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
.muted-list {
  margin-top: 8px;
  opacity: 0.86;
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
.compact-card {
  padding: 11px 14px 10px;
  border-radius: 14px;
  box-shadow: var(--glass-shadow-sm);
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
.card-quiet-ops {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  opacity: 0;
  transition: opacity 150ms var(--ease-out);
}
.sc-card:hover .card-quiet-ops,
.sc-card:focus-within .card-quiet-ops {
  opacity: 1;
}
.mini-op {
  width: 26px;
  height: 26px;
  border-radius: var(--radius-sm);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 130ms var(--ease-out), color 130ms var(--ease-out);
}
.mini-op:hover {
  background: color-mix(in srgb, var(--glass-tint) 42%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.mini-op.danger:hover {
  background: var(--danger-soft);
  color: var(--danger);
}

.sc-edit-title,
.sc-edit-body {
  width: 100%;
  border: 1px solid var(--glass-border-strong);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--glass-tint) 38%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  outline: none;
  padding: 7px 10px;
}
.sc-edit-title {
  font-size: 13px;
  font-weight: 600;
}
.sc-edit-body {
  font-size: 13.5px;
  line-height: 1.6;
  resize: vertical;
}
.sc-edit-ops {
  display: flex;
  align-items: center;
  gap: 6px;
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
.sc-empty-icon {
  width: 40px;
  height: 40px;
  border-radius: 12px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--accent-color);
  background: var(--glass-pill-bg);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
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
  .sc-input,
  .sc-edit-title,
  .sc-edit-body {
    font-size: 16px;
  }
}
@media (hover: none) {
  .card-quiet-ops {
    opacity: 0.85;
  }
}
</style>
