<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue'
import { Check, CornerUpLeft, ChevronRight } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { WhiteboardData } from '@/kernel/whiteboard'
import { lessonKey } from '@/kernel/whiteboardLesson'

const props = defineProps<{ inline?: WhiteboardData }>()
const emit = defineEmits<{ ask: [question: string] }>()
const lesson = inject(lessonKey, null)
const topics = computed(() => lesson?.path.value.topics ||
  (props.inline?.topics || []).map(name => ({ name, key: undefined })))
const current = computed(() => lesson?.current.value || props.inline?.topic || topics.value[0]?.name)
const source = lesson?.source
const disabled = computed(() => lesson?.disabled.value || props.inline?.streaming)
const error = lesson?.error
function select(item: { name: string; key?: string }) {
  if (lesson) lesson.select(item)
  else emit('ask', tr('继续主线，讲讲「{0}」。', [item.name]))
}
const track = ref<HTMLElement>()
const index = computed(() => Math.max(0, topics.value.findIndex(item => item.name === current.value)))
watch([index, track, () => source?.value], () => {
  const rail = track.value
  const item = rail?.children[index.value] as HTMLElement | undefined
  if (rail && item) rail.scrollLeft = item.offsetLeft - (rail.clientWidth - item.offsetWidth) / 2
}, { flush: 'post' })
</script>

<template>
  <nav v-if="topics.length || source || error" class="lesson" :aria-label="tr('学习主线')">
    <span v-if="error" role="alert" class="failure">{{ error }}</span>
    <button v-if="source" class="back" type="button" @click="lesson?.resume()">
      <CornerUpLeft :size="15" />{{ source.draw ? tr('返回原图') : tr('返回第 {0} 步', [source.step]) }}
    </button>
    <span v-else-if="topics.length" class="count">{{ index + 1 }} / {{ topics.length }}</span>
    <div ref="track" class="track">
      <button v-for="(item, i) in topics" :key="item.name" type="button"
        :aria-current="index === i ? 'step' : undefined"
        :class="{ visited: item.key }" :disabled="(!item.key && disabled) || (!!inline && i === index)"
        :title="item.key ? tr('回看「{0}」', [item.name]) : tr('开始学习「{0}」', [item.name])"
        @click="select(item)">
        <Check v-if="item.key && index !== i" :size="14" />
        <span>{{ item.name }}</span>
        <ChevronRight v-if="!item.key && index !== i" :size="13" />
      </button>
    </div>
  </nav>
</template>

<style scoped>
.lesson, .track, button { display:flex; align-items:center; min-width:0 }
.lesson {
  flex:none; gap:10px; padding:0 max(12px, var(--safe-right)) 0 max(12px, var(--safe-left));
  border-bottom:1px solid var(--glass-header-border); font-size:12px; color:var(--ink-muted);
}
.track {
  position:relative; gap:4px; overflow-x:auto; overscroll-behavior-x:contain;
  scrollbar-width:thin; flex:1; padding:4px 0;
}
button {
  flex:none; gap:4px; padding:0 10px; height:32px; border-radius:var(--radius-pill);
  color:inherit; font:inherit; white-space:nowrap;
}
button span { overflow:hidden; text-overflow:ellipsis; max-width:min(21ch, 44vw) }
button:hover, button:focus-visible { background:var(--glass-pill-bg) }
button.visited { color:var(--ink-secondary) }
button[aria-current], button.back { color:var(--accent-color); font-weight:600 }
button[aria-current] { background:color-mix(in srgb, var(--accent-color) 12%, transparent) }
.count { font-variant-numeric:tabular-nums; white-space:nowrap }
.failure { color:var(--danger) }
@media (pointer:coarse), (max-width:680px) {
  .lesson { gap:4px }
  .track { padding:0; scrollbar-width:none }
  button { height:44px }
  .back { padding:0 4px }
}
</style>
