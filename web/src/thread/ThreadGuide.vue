<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ChevronDown, ListOrdered } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { TurnView } from '@/kernel/types'
import PlanStrip from './PlanStrip.vue'

const props = defineProps<{
  planTurn?: TurnView
  turns: readonly TurnView[]
  viewport: HTMLElement | null
  browsing: boolean
  preview: boolean
  earlier: boolean
  loading: boolean
}>()
const emit = defineEmits<{ jump: [id: string], earlier: [] }>()
const root = ref<HTMLElement>()
const panel = ref<'plan' | 'outline' | null>(null)
const steps = computed(() => props.planTurn?.plan ?? [])
const completed = computed(() => steps.value.filter(step => step.status === 'completed').length)
const current = computed(() => steps.value.find(step => step.status === 'in_progress')
  ?? steps.value.find(step => step.status !== 'completed'))
const questions = computed(() => props.turns.filter(turn => turn.role === 'user'))
const active = ref('')
const compact = computed(() => props.preview && !panel.value && questions.value.length > 1)
const start = computed(() => compact.value
  ? Math.max(0, Math.min(questions.value.length - 3, questions.value.findIndex(turn => turn.id === active.value) - 1))
  : 0)
const visible = computed(() => compact.value ? questions.value.slice(start.value, start.value + 3) : questions.value)

watch(() => props.planTurn?.id, () => {
  if (panel.value === 'plan') panel.value = null
})

watch(panel, (mode, previous, cleanup) => {
  if (!mode) return
  function dismiss(event: Event) {
    if (!root.value?.contains(event.target as Node)) panel.value = null
  }
  document.addEventListener('pointerdown', dismiss)
  cleanup(() => document.removeEventListener('pointerdown', dismiss))
})

watch([compact, panel, () => props.viewport, () => questions.value.length], (_, previous, cleanup) => {
  const viewport = props.viewport
  if ((!compact.value && panel.value !== 'outline') || !viewport) return
  const edge = viewport.getBoundingClientRect().top + parseFloat(getComputedStyle(viewport).paddingTop || '0') + 2
  const rows = viewport.querySelectorAll<HTMLElement>('.turn-user[data-turn-id]')
  function locate() {
    let low = 0
    let high = rows.length
    while (low < high) {
      const middle = (low + high) >>> 1
      if (rows[middle].getBoundingClientRect().top <= edge) low = middle + 1
      else high = middle
    }
    active.value = rows[Math.max(0, low - 1)]?.dataset.turnId ?? ''
  }
  locate()
  viewport.addEventListener('scroll', locate, { passive: true })
  cleanup(() => viewport.removeEventListener('scroll', locate))
  if (compact.value) return
  nextTick(() => {
    const item = root.value?.querySelector<HTMLElement>('[aria-current="true"]')
    if (item?.parentElement) item.parentElement.scrollTop = item.offsetTop - item.parentElement.clientHeight / 2
  })
}, { flush: 'post', immediate: true })

function jump(id: string) {
  panel.value = null
  emit('jump', id)
}
</script>

<template>
  <div ref="root" class="guide" @keydown.esc="panel = null" @focusout="event => {
    if (event.relatedTarget && !root?.contains(event.relatedTarget as Node)) panel = null
  }">
    <button v-if="steps.length" class="progress" type="button" :aria-expanded="panel === 'plan'"
      @click="panel = panel === 'plan' ? null : 'plan'">
      <strong>{{ tr('执行计划') }} · {{ completed }}/{{ steps.length }}</strong>
      <span>{{ current?.content }}</span>
      <ChevronDown :size="15" />
    </button>
    <button v-if="(browsing || panel === 'outline') && (questions.length || earlier)"
      class="outline" type="button" :aria-label="tr('对话目录')" :title="tr('对话目录')"
      :aria-expanded="panel === 'outline'" @click="panel = panel === 'outline' ? null : 'outline'">
      <ListOrdered :size="17" />
    </button>
    <div v-if="panel === 'plan'" class="popup">
      <PlanStrip :steps="steps" />
    </div>
    <nav v-if="panel === 'outline' || compact" :key="String(compact)" class="popup index" :class="{ compact }" :aria-label="tr('对话目录')">
      <strong v-if="!compact">{{ tr('对话目录') }}</strong>
      <button v-if="earlier && !compact" type="button" :disabled="loading" @click="emit('earlier')">
        {{ loading ? tr('正在加载…') : tr('加载更早的消息') }}
      </button>
      <button v-for="(question, index) in visible" :key="question.id" type="button"
        :aria-current="active === question.id" @click="jump(question.id)">
        <small>{{ start + index + 1 }}</small>
        <span>{{ question.content.trim().slice(0, 180) || tr('消息') }}</span>
      </button>
    </nav>
  </div>
</template>

<style scoped>
.guide {
  position: absolute;
  z-index: 15;
  inset: calc(var(--topbar-height) + var(--safe-top) + 6px) 14px auto;
  display: flex;
  justify-content: flex-end;
  gap: 6px;
  pointer-events: none;
  color: var(--ink-primary);
  font-size: 13px;
}
.guide > * {
  pointer-events: auto;
  background: var(--glass-popover-frosted-bg);
  backdrop-filter: var(--glass-blur-md);
  border: 1px solid var(--glass-border-strong);
  box-shadow: var(--glass-command-shadow);
  border-radius: 18px;
}
button {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 9px;
  min-height: 36px;
  min-width: 36px;
  font: inherit;
  color: inherit;
  cursor: pointer;
}
.progress {
  width: min(100%, 540px);
  min-width: 0;
  margin: auto;
  padding: 0 12px;
  white-space: nowrap;
}
.progress span {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  text-align: left;
}
strong, small, button[aria-current="true"] { color: var(--accent-color); }
.popup {
  position: absolute;
  top: 42px;
  width: min(100%, 540px);
  left: 50%;
  transform: translateX(-50%);
  max-height: 45vh;
  overflow: auto;
  overscroll-behavior: contain;
  overflow-wrap: anywhere;
}
.popup :deep(.plan-card) { margin: 0; }
.index {
  left: auto;
  right: 0;
  transform: none;
  width: min(100%, 320px);
  padding: 10px;
}
.index strong { display: block; padding: 5px 8px; }
.index.compact { width: min(60%, 210px); padding: 4px; }
.index.compact span { -webkit-line-clamp: 1; }
.index button {
  width: 100%;
  justify-content: flex-start;
  padding: 8px;
  text-align: left;
  border-radius: 10px;
}
.index button:hover, .index button[aria-current="true"] { background: var(--glass-border); }
.index span {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
</style>
