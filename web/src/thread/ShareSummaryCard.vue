<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { Check, ChevronDown, ChevronUp, Loader2, Pencil, RefreshCw, Sparkles, X } from 'lucide-vue-next'
import type { ShareSummaryView } from '@/kernel/types'
import { useStudioStore } from '@/stores/studio'

const props = withDefaults(
  defineProps<{
    targetType: 'thread' | 'workspace'
    targetId: string
    ownerUserId?: number
    summary?: ShareSummaryView | null
    isOwner?: boolean
    ownerName?: string
  }>(),
  {
    ownerUserId: undefined,
    summary: null,
    isOwner: false,
    ownerName: '',
  },
)

const studio = useStudioStore()
const collapsed = ref(false)
const editing = ref(false)
const draftText = ref('')
const draftHighlights = ref('')
const saving = ref(false)
const regenerating = ref(false)

const effectiveSummary = computed<ShareSummaryView | null>(() => {
  if (props.summary) return props.summary
  if (props.targetType === 'thread') {
    if (props.isOwner) return studio.ownShares.threads[props.targetId]?.summary || null
    return studio.sharedThreadById.get(props.targetId)?.summary || null
  }
  if (props.isOwner) return studio.ownShares.workspaces[props.targetId]?.summary || null
  return studio.activeWorkspaceSummary || null
})

const hasDisplayableState = computed(() => {
  const s = effectiveSummary.value
  if (!s) return false
  if (s.status === 'generating' || s.status === 'error') return true
  return s.status === 'ready' && (Boolean(s.summary?.trim()) || (s.highlights?.length || 0) > 0)
})

const dismissed = computed(() =>
  !props.isOwner &&
  studio.isShareSummaryDismissed(props.targetType, props.targetId, effectiveSummary.value, props.ownerUserId),
)

const headingLabel = computed(() =>
  props.targetType === 'workspace' ? tr('项目速览') : tr('会话摘要'),
)

watch(
  () => [props.targetType, props.targetId],
  () => {
    editing.value = false
    collapsed.value = false
  },
)

function startEdit() {
  const s = effectiveSummary.value
  draftText.value = s?.summary || ''
  draftHighlights.value = (s?.highlights || []).join('\n')
  editing.value = true
  collapsed.value = false
}

function cancelEdit() {
  editing.value = false
}

async function saveEdit() {
  if (saving.value) return
  const text = draftText.value.trim()
  const highlights = draftHighlights.value
    .split('\n')
    .map((l) => l.replace(/^[-•*]\s*/, '').trim())
    .filter(Boolean)
  if (!text) return
  saving.value = true
  try {
    await studio.updateShareSummary({
      targetType: props.targetType,
      targetId: props.targetId,
      summary: text,
      highlights,
    })
    editing.value = false
  } catch (e: unknown) {
    studio.setError(e instanceof Error && e.message ? e.message : tr('保存摘要失败'))
  } finally {
    saving.value = false
  }
}

async function regenerate() {
  if (regenerating.value) return
  regenerating.value = true
  try {
    await studio.regenerateShareSummary({
      targetType: props.targetType,
      targetId: props.targetId,
    })
  } catch (e: unknown) {
    studio.setError(e instanceof Error && e.message ? e.message : tr('重新生成摘要失败'))
  } finally {
    regenerating.value = false
  }
}

function dismiss() {
  const stamp = effectiveSummary.value?.updatedAt || effectiveSummary.value?.generatedAt || '1'
  studio.dismissShareSummary(props.targetType, props.targetId, stamp, props.ownerUserId)
}

function reopen() {
  studio.reopenShareSummary(props.targetType, props.targetId, props.ownerUserId)
}
</script>

<template>
  <div v-if="hasDisplayableState && dismissed" class="summary-reopen-wrap">
    <button type="button" class="summary-reopen-pill" @click="reopen">
      <Sparkles :size="12" />
      <span>{{ headingLabel }}</span>
    </button>
  </div>

  <section
    v-else-if="hasDisplayableState"
    class="share-summary-card"
    :class="{ collapsed, generating: effectiveSummary?.status === 'generating' }"
    :aria-label="headingLabel"
  >
    <header class="summary-head">
      <button
        type="button"
        class="summary-toggle-main"
        :aria-expanded="!collapsed"
        @click="collapsed = !collapsed"
      >
        <Sparkles :size="13.5" class="summary-ic" />
        <span class="summary-title">{{ headingLabel }}</span>
        <span v-if="ownerName && !isOwner" class="summary-owner">{{ tr('由 {0} 共享', [ownerName]) }}</span>
        <span v-if="effectiveSummary?.status === 'generating'" class="summary-badge generating">
          <Loader2 :size="11" class="spin" />
          <span>{{ tr('正在生成速览摘要…') }}</span>
        </span>
      </button>

      <div class="summary-ops">
        <template v-if="isOwner && !editing">
          <button
            type="button"
            class="summary-op-btn"
            :title="tr('编辑摘要')"
            :aria-label="tr('编辑摘要')"
            @click="startEdit"
          >
            <Pencil :size="12" />
          </button>
          <button
            type="button"
            class="summary-op-btn"
            :disabled="regenerating || effectiveSummary?.status === 'generating'"
            :title="tr('重新生成摘要')"
            :aria-label="tr('重新生成摘要')"
            @click="regenerate"
          >
            <RefreshCw :size="12" :class="{ spin: regenerating || effectiveSummary?.status === 'generating' }" />
          </button>
        </template>
        <button
          type="button"
          class="summary-op-btn"
          :title="collapsed ? tr('展开') : tr('收起')"
          :aria-label="collapsed ? tr('展开') : tr('收起')"
          @click="collapsed = !collapsed"
        >
          <ChevronDown v-if="collapsed" :size="13" />
          <ChevronUp v-else :size="13" />
        </button>
        <button
          v-if="!isOwner"
          type="button"
          class="summary-op-btn"
          :title="tr('隐藏速览')"
          :aria-label="tr('隐藏速览')"
          @click="dismiss"
        >
          <X :size="12.5" />
        </button>
      </div>
    </header>

    <div v-if="!collapsed" class="summary-body">
      <div v-if="editing" class="summary-editor">
        <textarea
          v-model="draftText"
          rows="2"
          class="summary-input"
          :placeholder="tr('用 1~2 句话介绍这个共享内容…')"
        />
        <textarea
          v-model="draftHighlights"
          rows="3"
          class="summary-input"
          :placeholder="tr('关键要点（每行一条）…')"
        />
        <div class="summary-edit-actions">
          <button type="button" class="btn btn-ghost btn-sm" :disabled="saving" @click="cancelEdit">
            {{ tr('取消') }}
          </button>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="saving || !draftText.trim()"
            @click="saveEdit"
          >
            <Loader2 v-if="saving" :size="12" class="spin" />
            <Check v-else :size="12" />
            <span>{{ tr('保存摘要') }}</span>
          </button>
        </div>
      </div>

      <div v-else-if="effectiveSummary?.status === 'generating'" class="summary-skeleton" aria-busy="true">
        <span class="skel-line wide" />
        <span class="skel-line mid" />
      </div>

      <div v-else-if="effectiveSummary?.status === 'error'" class="summary-err">
        <span>{{ tr('速览摘要暂不可用') }}</span>
        <button v-if="isOwner" type="button" class="btn btn-outline btn-sm" :disabled="regenerating" @click="regenerate">
          <RefreshCw :size="11.5" />
          <span>{{ tr('重试') }}</span>
        </button>
      </div>

      <template v-else-if="effectiveSummary">
        <p v-if="effectiveSummary.summary" class="summary-text">{{ effectiveSummary.summary }}</p>
        <ul v-if="effectiveSummary.highlights?.length" class="summary-highlights">
          <li v-for="(item, idx) in effectiveSummary.highlights" :key="idx">{{ item }}</li>
        </ul>
      </template>
    </div>
  </section>
</template>

<style scoped>
.summary-reopen-wrap {
  display: flex;
  justify-content: flex-start;
  margin-bottom: 10px;
}
.summary-reopen-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 10px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-meta);
  font-weight: 550;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-pill-bg);
  border: 1px solid var(--glass-rim-border-side);
  box-shadow: var(--glass-pill-shadow);
  transition: color 140ms var(--ease-out), border-color 140ms var(--ease-out);
}
.summary-reopen-pill:hover {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 38%, var(--glass-rim-border-side));
}

.share-summary-card {
  margin-bottom: 14px;
  padding: 11px 14px;
  border-radius: 16px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-sm);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
}
.share-summary-card.collapsed {
  padding-top: 8px;
  padding-bottom: 8px;
}
.summary-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.summary-toggle-main {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  text-align: left;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.summary-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.summary-title {
  font-size: 12.5px;
  font-weight: 600;
  white-space: nowrap;
}
.summary-owner {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.summary-badge.generating {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
  padding: 1px 7px;
  border-radius: var(--radius-pill);
  white-space: nowrap;
}
.summary-ops {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  flex-shrink: 0;
}
.summary-op-btn {
  width: 24px;
  height: 24px;
  border-radius: 7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 120ms ease, color 120ms ease;
}
.summary-op-btn:hover:not(:disabled) {
  background: var(--bg-hover);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.summary-body {
  margin-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.summary-text {
  margin: 0;
  font-size: 13px;
  line-height: 1.55;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  white-space: pre-wrap;
  word-break: break-word;
}
.summary-highlights {
  margin: 0;
  padding-left: 16px;
  display: flex;
  flex-direction: column;
  gap: 3px;
  font-size: 12.5px;
  line-height: 1.5;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.summary-skeleton {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 2px 0;
}
.skel-line {
  display: block;
  height: 10px;
  border-radius: 99px;
  background: linear-gradient(
    90deg,
    color-mix(in srgb, var(--ink-muted) 12%, transparent) 0%,
    color-mix(in srgb, var(--accent-color) 20%, transparent) 50%,
    color-mix(in srgb, var(--ink-muted) 12%, transparent) 100%
  );
  background-size: 200% 100%;
  animation: skelShimmer 1.4s ease-in-out infinite;
}
.skel-line.wide {
  width: 86%;
}
.skel-line.mid {
  width: 62%;
}
@keyframes skelShimmer {
  0% { background-position: 200% 0; }
  100% { background-position: -200% 0; }
}
.summary-err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 12.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.summary-editor {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.summary-input {
  width: 100%;
  padding: 7px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-subtle);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 12.5px;
  line-height: 1.5;
  resize: vertical;
  outline: none;
}
.summary-input:focus {
  border-color: var(--accent-color);
}
.summary-edit-actions {
  display: flex;
  justify-content: flex-end;
  gap: 6px;
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}
</style>
