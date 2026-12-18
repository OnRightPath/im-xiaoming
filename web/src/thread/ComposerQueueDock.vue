<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { ArrowUpToLine, ChevronDown, ChevronUp, Trash2, X, Zap } from 'lucide-vue-next'
import type { QueueItem } from '@/kernel/types'
import { shortcutTitle } from '@/shortcuts/preferences'

const props = defineProps<{
  items: QueueItem[]
  expanded: boolean
  running: boolean
  catchPulse: boolean
  zapPulseId: string
}>()

const emit = defineEmits<{
  'update:expanded': [val: boolean]
  prioritize: [itemId: string, interrupt: boolean]
  remove: [itemId: string]
  revise: [itemId: string, value: string | number, expected: QueueItem[]]
  clear: []
}>()

const nextItem = computed(() =>
  props.items.length ? props.items[0] : null,
)
const editing = ref('')
const text = ref('')
const snapshot = ref<QueueItem[]>([])
const dragging = ref('')
function start(item: QueueItem) {
  editing.value = item.id
  text.value = item.content
  snapshot.value = props.items.map(i => ({ ...i }))
}
function save() {
  if (!text.value.trim()) return
  emit('revise', editing.value, text.value, snapshot.value)
}
watch(() => props.items, items => {
  if (editing.value && items.some(i => i.id === editing.value && i.content === text.value.trim())) editing.value = ''
}, { deep: true })
function drop(index: number) {
  if (dragging.value) emit('revise', dragging.value, index, snapshot.value)
  dragging.value = ''
}
</script>

<template>
  <div
    v-if="items.length && nextItem"
    class="queue-dock"
    :class="{ expanded, 'catch-pulse': catchPulse }"
  >
    <!-- Expanded Liquid Glass Queue List (shows all queued items in execution order) -->
    <div v-if="expanded" class="queue-panel">
      <div class="queue-panel-head">
        <span class="queue-dot" />
        <span class="queue-label">{{ tr("排队") }} {{ items.length }}</span>
        <span class="queue-sub">{{ tr("按顺序依次执行") }}</span>
        <div class="queue-head-ops">
          <button
            type="button"
            class="queue-act-btn"
            :title="tr('收起队列')"
            @click="emit('update:expanded', false)"
          >
            <ChevronDown :size="13" />
          </button>
          <button
            type="button"
            class="queue-act-btn danger"
            :title="tr('清空全部排队')"
            @click="emit('clear')"
          >
            <Trash2 :size="12" />
          </button>
        </div>
      </div>

      <div class="queue-list">
        <div v-for="(item, idx) in items" :key="item.id" class="queue-item" :draggable="!editing" @dragend="dragging = ''"
          @dragstart="dragging = item.id; snapshot = items.map(i => ({ ...i }))"
          @dragover.prevent @drop.prevent="drop(idx)">
          <span class="queue-idx" :class="{ next: idx === 0 }">
            {{ idx === 0 ? tr("下一条") : `#${idx + 1}` }}
          </span>
          <div v-if="editing === item.id">
            <textarea v-model="text" :aria-label="tr('编辑排队消息')" />
            <button type="button" @click="save">{{ tr('保存') }}</button>
            <button type="button" @click="editing = ''">{{ tr('取消') }}</button>
          </div>
          <button v-else type="button" class="queue-item-text" :title="tr('编辑排队消息')" @click="start(item)">{{ item.content }}</button>
          <span v-if="idx === items.length - 1 && items.length > 1" class="queue-latest-tag"> {{ tr("最新") }} </span>
          <div class="queue-item-ops">
            <button
              v-if="idx > 0"
              type="button"
              class="queue-act-btn labeled"
              :title="tr('插队到最前（下一条执行）')"
              @click="emit('prioritize', item.id, false)"
            >
              <ArrowUpToLine :size="12" />{{ tr('接着做') }}
            </button>
            <button
              type="button"
              class="queue-act-btn accent labeled"
              :class="{ 'zap-spark': zapPulseId === item.id }"
              :title="running ? tr('立即插队（打断当前并马上执行）') : tr('置顶优先执行')"
              @click="emit('prioritize', item.id, running)"
            >
              <Zap :size="12" />{{ running ? tr('打断执行') : tr('置顶') }}
            </button>
            <button
              type="button"
              class="queue-act-btn danger"
              :title="tr('移除这条排队消息')"
              @click="emit('remove', item.id)"
            >
              <X :size="12" />
            </button>
          </div>
        </div>
      </div>
    </div>


    <div v-else class="queue-strip">
      <button
        type="button"
        class="queue-summary-btn"
        :title="shortcutTitle('composer.queue', items.length > 1 ? tr('点击展开全部排队消息') : tr('点击查看完整排队消息'))"
        @click="emit('update:expanded', true)"
      >
        <span class="queue-dot" />
        <span class="queue-label">{{ tr("排队") }} {{ items.length }}</span>
        <span>{{ tr("下一条") }}</span><span class="queue-preview">{{ nextItem.content }}</span>
      </button>

    </div>
  </div>
</template>

<style scoped>
.queue-dock {
  margin-bottom: 8px;
  transform-origin: center bottom;
  animation: queueStripEnter 260ms var(--ease-recoil);
}
/* Keep opacity at 1 throughout entrance so Chromium SVG & WebKit backdrop-filter stay pixel-locked */
@keyframes queueStripEnter {
  0% {
    transform: translate3d(0, 8px, 0) scale(0.985);
  }
  100% {
    transform: translate3d(0, 0, 0) scale(1);
  }
}
.queue-dock.catch-pulse {
  animation: queueCatch 380ms var(--ease-recoil);
}
@keyframes queueCatch {
  0% { transform: scale(0.96) translateY(4px); }
  45% { transform: scale(1.018) translateY(-2px); }
  100% { transform: scale(1) translateY(0); }
}

.queue-strip,
.queue-panel {
  position: relative;
  background: var(--glass-queue-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-composer-rim-top) var(--glass-composer-rim-side) var(--glass-composer-rim-bottom);
  box-shadow: var(--glass-queue-shadow);
  backdrop-filter: var(--glass-queue-blur);
  -webkit-backdrop-filter: var(--glass-queue-blur);
  font-size: var(--ui-font-control);
}

.queue-strip {
  border-radius: var(--radius-pill);
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 5px 6px 5px 14px;
}
.queue-summary-btn {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: var(--ui-control-h-sm);
  text-align: left;
}
.queue-strip-ops,
.queue-head-ops,
.queue-item-ops {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  flex-shrink: 0;
}

.queue-panel {
  border-radius: 20px;
  padding: 8px 10px 9px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  box-shadow: var(--glass-composer-shadow);
}
.queue-panel-head {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 0 2px 3px 6px;
}
.queue-sub {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.queue-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 186px;
  overflow-y: auto;
}
.queue-item {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 5px 5px 5px 9px;
  border-radius: 12px;
  background: color-mix(in srgb, var(--glass-tint) 18%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  box-shadow: var(--glass-highlight-subtle);
  transition: background 120ms var(--ease-out), border-color 120ms var(--ease-out);
}
.queue-item:hover {
  background: color-mix(in srgb, var(--glass-tint) 32%, transparent);
  border-color: var(--glass-border);
}
.queue-idx {
  font-size: var(--ui-font-meta);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  padding: 2px 7px;
  border-radius: var(--radius-pill);
  background: color-mix(in srgb, var(--ink-muted) 10%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 60%, transparent);
  box-shadow: inset 0 1px 0 var(--glass-light-diffuse);
  white-space: nowrap;
  flex-shrink: 0;
}
.queue-idx.next {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 13%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 28%, transparent);
}
.queue-item-text {
  flex: 1;
  min-width: 0;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: var(--ui-font-sub);
  line-height: 1.42;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-word;
}
.queue-latest-tag {
  font-size: var(--ui-font-meta);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  flex-shrink: 0;
}

.queue-act-btn {
  width: calc(30px * var(--ui-scale));
  height: calc(30px * var(--ui-scale));
  border-radius: var(--radius-pill);
  border: 1px solid transparent;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition:
    background 120ms var(--ease-out),
    border-color 120ms var(--ease-out),
    color 120ms var(--ease-out),
    box-shadow 170ms var(--ease-liquid),
    filter 150ms var(--ease-out);
}
.queue-act-btn:active {
  filter: brightness(1.07);
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--glass-rim-border-top));
  box-shadow: var(--glass-refract-rim), var(--glass-refract-glow);
  transition-duration: 80ms;
}
.queue-act-btn.zap-spark {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 36%, transparent);
  animation: zapSpark 280ms var(--ease-liquid);
}
@keyframes zapSpark {
  0% { filter: brightness(1.16); box-shadow: var(--glass-refract-rim), var(--glass-refract-glow); }
  100% { filter: brightness(1); box-shadow: none; }
}
.queue-act-btn:hover {
  background: var(--glass-pill-bg);
  border-color: color-mix(in srgb, var(--glass-border) 75%, transparent);
  box-shadow: var(--glass-highlight-subtle);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.queue-act-btn.accent:hover {
  background: color-mix(in srgb, var(--accent-color) 16%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 32%, transparent);
  color: var(--accent-color);
}
.queue-act-btn.danger:hover {
  background: var(--danger-soft);
  border-color: color-mix(in srgb, var(--danger) 28%, transparent);
  color: var(--danger);
}

.queue-dot {
  position: relative;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--accent-color);
  box-shadow: 0 0 6px color-mix(in srgb, var(--accent-color) 60%, transparent);
  flex-shrink: 0;
}
.queue-dock.catch-pulse .queue-dot::after {
  content: '';
  position: absolute;
  inset: -3px;
  border-radius: 50%;
  border: 1.5px solid var(--accent-color);
  animation: dotRipple 420ms var(--ease-tactile) forwards;
}
@keyframes dotRipple {
  0% { transform: scale(0.7); opacity: 0.9; }
  100% { transform: scale(2.4); opacity: 0; }
}
.queue-label {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
}
.queue-preview {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

@media (max-width: 768px) {
  .queue-panel {
    border-radius: 22px;
  }
}

@supports not ((backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px))) {
  .queue-strip,
  .queue-panel {
    background: color-mix(in srgb, var(--bg-elevated) 92%, var(--glass-tint));
  }
}
.queue-item .labeled { width:auto; padding-inline:6px; gap:4px; font-size:var(--ui-font-control); white-space:nowrap; }
.queue-item textarea { width:100%; color:var(--ink-primary); background:var(--bg-surface); }
.queue-item-text { text-align:left; }
@media(max-width:600px) { .queue-item {flex-wrap:wrap;} .queue-item-ops {margin-left:auto;} .queue-item .queue-act-btn {min-height:40px;} }
</style>
