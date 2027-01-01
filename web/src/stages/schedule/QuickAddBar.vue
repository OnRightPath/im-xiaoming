<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { Bell, Calendar, Flag, Plus, Repeat, Sparkles, X } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { AgendaItem, AgendaSlot } from '@/kernel/journal.generated'
import type { ScheduleSeed } from '@/stores/stageStore'
import {
  addDaysKey,
  formatHumanDate,
  localZone,
  newAction,
  newItem,
  parsePlan,
  PRIORITY_META,
  type AgendaPriority,
} from './planning'

const props = defineProps<{
  todayKey: string
  defaultDate?: string
  defaultTag?: string
  busy?: boolean
  seed?: ScheduleSeed | null
}>()

const emit = defineEmits<{
  create: [item: AgendaItem]
  askAi: [text: string]
  clearSeed: []
}>()

const inputEl = ref<HTMLInputElement | null>(null)
const text = ref('')
const focused = ref(false)
const aiMode = ref(false)
const manualDate = ref('')
const manualTime = ref('')
const suppressDefaultDate = ref(false)
const manualPriority = ref<AgendaPriority | null>(null)
const manualRemind = ref<boolean | null>(null)
const dateMenuOpen = ref(false)
const prioMenuOpen = ref(false)

const parsed = computed(() => parsePlan(text.value))
const effectivePriority = computed<AgendaPriority>(() => manualPriority.value ?? parsed.value?.priority ?? 0)
const effectiveTags = computed(() => {
  const list = [...(parsed.value?.tags || [])]
  if (props.defaultTag && !list.includes(props.defaultTag)) list.unshift(props.defaultTag)
  return list
})
const effectiveSlot = computed<AgendaSlot>(() => {
  if (manualDate.value) {
    return { start: manualTime.value ? `${manualDate.value}T${manualTime.value}` : manualDate.value }
  }
  if (parsed.value?.slot && (parsed.value.slot.start || parsed.value.slot.due)) {
    return parsed.value.slot
  }
  if (props.defaultDate && !suppressDefaultDate.value) return { start: props.defaultDate }
  return {}
})
const effectiveRemind = computed(() => {
  if (manualRemind.value !== null) return manualRemind.value
  return Boolean(parsed.value?.remind)
})
const effectiveRepeat = computed(() => parsed.value?.repeat || '')
const hasEffectiveTime = computed(() => Boolean(effectiveSlot.value.start || effectiveSlot.value.due))

const dateChipLabel = computed(() => {
  if (manualDate.value) {
    return `${formatHumanDate(manualDate.value, props.todayKey)}${manualTime.value ? ' ' + manualTime.value : ''}`
  }
  if (parsed.value?.dateLabel) return parsed.value.dateLabel
  if (props.defaultDate && !suppressDefaultDate.value) return formatHumanDate(props.defaultDate, props.todayKey)
  return ''
})

const showPreview = computed(() =>
  Boolean(
    text.value.trim() && (
      dateChipLabel.value ||
      effectivePriority.value > 0 ||
      effectiveTags.value.length > 0 ||
      effectiveRemind.value ||
      effectiveRepeat.value ||
      aiMode.value ||
      parsed.value?.watch ||
      props.seed
    ),
  ),
)

watch(() => props.seed, seed => {
  if (!seed) return
  const draft = newItem(seed)
  if (seed.source?.kind === 'agenda' && seed.source.ref === 'slash') {
    resetFields()
    text.value = seed.text || ''
    void nextTick(() => inputEl.value?.focus())
    return
  }
  text.value = draft.title || seed.text || ''
  const slot = draft.schedule.slot
  const primary = slot.start || slot.due || ''
  manualDate.value = primary.slice(0, 10)
  manualTime.value = primary.length > 10 ? primary.slice(11, 16) : ''
  manualPriority.value = (draft.priority as AgendaPriority) || null
  manualRemind.value = draft.actions.some(a => a.executorKind === 'reminder') ? true : null
  aiMode.value = false
  void nextTick(() => inputEl.value?.focus())
}, { immediate: true })

function closePopovers() {
  dateMenuOpen.value = false
  prioMenuOpen.value = false
}

function resetFields() {
  text.value = ''
  manualDate.value = ''
  manualTime.value = ''
  suppressDefaultDate.value = false
  manualPriority.value = null
  manualRemind.value = null
  aiMode.value = false
  closePopovers()
}

function resetForm() {
  resetFields()
  if (props.seed) emit('clearSeed')
}

function submit() {
  const raw = text.value.trim()
  if (!raw || props.busy) return
  if (aiMode.value) {
    emit('askAi', raw)
    resetForm()
    return
  }

  let item: AgendaItem
  if (props.seed && !(props.seed.source?.kind === 'agenda' && props.seed.source.ref === 'slash')) {
    item = newItem(props.seed)
    const p = parsed.value
    item.title = (p?.title || raw).slice(0, 240)
    if (manualDate.value) {
      const val = manualTime.value ? `${manualDate.value}T${manualTime.value}` : manualDate.value
      item.schedule.slot = item.schedule.slot.due && !item.schedule.slot.start ? { due: val } : { start: val }
    }
    item.priority = effectivePriority.value
    item.tags = effectiveTags.value
    if (effectiveRemind.value && !item.actions.some(a => a.executorKind === 'reminder')) {
      item.actions.push(newAction('reminder', item.schedule.slot))
    } else if (manualRemind.value === false) {
      item.actions = item.actions.filter(a => a.executorKind !== 'reminder')
    }
  } else {
    const p = parsed.value
    const slot = { ...effectiveSlot.value }
    const actions = effectiveRemind.value ? [newAction('reminder', slot)] : []
    item = {
      id: '',
      version: 0,
      title: (p?.title || raw).slice(0, 240),
      description: '',
      priority: effectivePriority.value,
      tags: effectiveTags.value,
      owner: 'me',
      source: { kind: 'agenda', ref: 'quick-add' },
      schedule: {
        timezone: localZone,
        repeat: effectiveRepeat.value,
        every: 1,
        slot,
      },
      position: 0,
      actions,
      done: false,
      updatedAt: new Date().toISOString(),
    }
  }

  emit('create', item)
  resetForm()
}

function pickDate(dayKey: string) {
  manualDate.value = dayKey
  suppressDefaultDate.value = !dayKey
  if (!dayKey) manualTime.value = ''
  dateMenuOpen.value = false
}

const repeatLabels: Record<string, string> = {
  daily: '每天',
  weekly: '每周',
  monthly: '每月',
}

defineExpose({ focus: () => inputEl.value?.focus() })
</script>

<template>
  <div class="sch-quick-wrap" @click="closePopovers">
    <form class="sch-quick-box" :class="{ focused, 'ai-active': aiMode }" @submit.prevent="submit">
      <div class="sch-quick-row">
        <span class="sch-quick-lead" :class="{ ai: aiMode }">
          <Sparkles v-if="aiMode" :size="16" />
          <Plus v-else :size="16" />
        </span>

        <input
          ref="inputEl"
          v-model="text"
          class="sch-quick-input"
          maxlength="240"
          :placeholder="aiMode
            ? tr('向小明描述智能日程或持续关注，如：每天早晚盯公示页，有变化通知我')
            : tr('添加日程，回车创建（如：明天下午3点 产品评审 !高 #工作）')"
          @focus="focused = true"
          @blur="focused = false"
          @keydown.esc="closePopovers"
        />

        <div class="sch-quick-tools" @click.stop>
          <button
            type="button"
            class="sch-tool-btn sch-ai-toggle"
            :class="{ active: aiMode }"
            :aria-pressed="aiMode"
            :title="aiMode ? tr('切回直接创建') : tr('交给小明智能安排或托管')"
            @click="aiMode = !aiMode"
          >
            <Sparkles :size="14" />
            <span class="sch-tool-label">{{ tr('交给小明') }}</span>
          </button>

          <template v-if="!aiMode">
            <button
              type="button"
              class="sch-tool-btn"
              :class="{ active: Boolean(manualDate) }"
              :title="tr('设置日期与时间')"
              @click="dateMenuOpen = !dateMenuOpen; prioMenuOpen = false"
            >
              <Calendar :size="14" />
            </button>

            <button
              type="button"
              class="sch-tool-btn"
              :class="{ active: effectivePriority > 0 }"
              :style="effectivePriority > 0 ? { color: PRIORITY_META[effectivePriority].colorVar } : undefined"
              :title="tr('设置优先级')"
              @click="prioMenuOpen = !prioMenuOpen; dateMenuOpen = false"
            >
              <Flag :size="14" />
            </button>

            <button
              type="button"
              class="sch-tool-btn"
              :class="{ active: effectiveRemind }"
              :aria-pressed="effectiveRemind"
              :title="effectiveRemind ? tr('已开启到期提醒') : tr('开启到期提醒')"
              @click="manualRemind = !effectiveRemind"
            >
              <Bell :size="14" />
            </button>
          </template>

          <button
            v-if="text.trim()"
            type="submit"
            class="sch-quick-submit"
            :class="{ ai: aiMode }"
            :disabled="busy"
          >
            {{ aiMode ? tr('发送') : tr('添加') }}
          </button>

          <div v-if="dateMenuOpen" class="sch-popover sch-popover-date">
            <div class="sch-preset-row">
              <button type="button" class="sch-preset-btn" @click="pickDate(todayKey)">{{ tr('今天') }}</button>
              <button type="button" class="sch-preset-btn" @click="pickDate(addDaysKey(todayKey, 1))">{{ tr('明天') }}</button>
              <button type="button" class="sch-preset-btn" @click="pickDate(addDaysKey(todayKey, 7))">{{ tr('下周') }}</button>
            </div>
            <label class="sch-pop-field">
              <span>{{ tr('日期') }}</span>
              <input v-model="manualDate" type="date" />
            </label>
            <label class="sch-pop-field">
              <span>{{ tr('时间') }}</span>
              <input v-model="manualTime" type="time" :disabled="!manualDate" />
            </label>
            <div class="sch-pop-foot">
              <button type="button" class="sch-ghost-btn danger" @click="pickDate('')">{{ tr('清除') }}</button>
              <button type="button" class="sch-primary-btn sm" @click="dateMenuOpen = false">{{ tr('确定') }}</button>
            </div>
          </div>

          <div v-if="prioMenuOpen" class="sch-popover sch-popover-prio">
            <button
              v-for="p in ([3, 2, 1, 0] as AgendaPriority[])"
              :key="p"
              type="button"
              class="sch-pop-item"
              :class="{ active: effectivePriority === p }"
              @click="manualPriority = p; prioMenuOpen = false"
            >
              <Flag :size="13" :style="{ color: PRIORITY_META[p].colorVar }" />
              <span>{{ tr(PRIORITY_META[p].label) }}</span>
            </button>
          </div>
        </div>
      </div>

      <div v-if="showPreview" class="sch-nlp-bar">
        <span v-if="seed" class="sch-chip accent">
          {{ seed.source?.ref === 'slash' ? tr('个人日程 · 待确认') : tr('来自草稿') }}
          <button type="button" class="sch-chip-x" :aria-label="tr('取消')" @click="resetForm"><X :size="11" /></button>
        </span>
        <span v-if="aiMode" class="sch-chip ai">
          <Sparkles :size="11" />{{ tr('交由小明对话安排') }}
        </span>
        <template v-else>
          <span v-if="dateChipLabel" class="sch-chip accent">
            {{ dateChipLabel }}
            <button v-if="manualDate || (defaultDate && !suppressDefaultDate && !parsed?.dateLabel)" type="button" class="sch-chip-x" :aria-label="tr('清除日期')" @click="pickDate('')"><X :size="11" /></button>
          </span>
          <span v-if="effectiveRepeat" class="sch-chip">
            <Repeat :size="11" />{{ tr(repeatLabels[effectiveRepeat] || effectiveRepeat) }}
          </span>
          <span
            v-if="effectivePriority > 0"
            class="sch-chip"
            :style="{ color: PRIORITY_META[effectivePriority].colorVar }"
          >
            {{ tr(PRIORITY_META[effectivePriority].label) }}
          </span>
          <span v-for="tag in effectiveTags" :key="tag" class="sch-chip">#{{ tag }}</span>
          <span v-if="effectiveRemind && hasEffectiveTime" class="sch-chip accent">
            <Bell :size="11" />{{ tr('准时提醒') }}
          </span>
          <button
            v-if="parsed?.watch"
            type="button"
            class="sch-chip ai clickable"
            @click="aiMode = true"
          >
            <Sparkles :size="11" />{{ tr('识别为持续关注，点击交给小明配置') }}
          </button>
        </template>
      </div>
    </form>
  </div>
</template>
