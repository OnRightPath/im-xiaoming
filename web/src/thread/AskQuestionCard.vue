<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, ref } from 'vue'
import { Check, CheckCircle2, MessageSquarePlus, Send } from 'lucide-vue-next'
import { formatAskOption } from '@/kernel/askQuestion'
import { hasMathDelimiters, renderMathText } from '@/kernel/markdown'
import type { AskCardItem } from '@/kernel/types'
import { handleEnterKey } from '@/utils/imeGuard'

const props = withDefaults(
  defineProps<{
    cards: AskCardItem[]
    answered?: boolean
    disabled?: boolean
    triggeredByName?: string
    readOnly?: boolean
    submitHandler?: (answer: string) => Promise<unknown> | unknown
  }>(),
  {
    answered: false,
    disabled: false,
    triggeredByName: undefined,
    readOnly: false,
  },
)

const emit = defineEmits<{ submit: [answer: string] }>()

const cardRoot = ref<HTMLElement | null>(null)
const picked = ref<Record<number, number[]>>({})
const customOpen = ref<Record<number, boolean>>({})
const customText = ref<Record<number, string>>({})
const submitting = ref(false)
const submitted = ref(false)

const isReadonly = computed(() => submitting.value || submitted.value || props.answered || props.disabled)
const needsSubmitButton = computed(
  () => props.cards.length > 1 || props.cards.some((c) => c.multiSelect),
)

const formattedCards = computed(() =>
  (props.cards || []).map((card) => ({
    ...card,
    formattedOptions: (card.options || []).map((opt) => formatAskOption(opt)),
  })),
)

function hasSelection(idx: number): boolean {
  const sel = picked.value[idx] || []
  const custom = (customText.value[idx] || '').trim()
  return sel.length > 0 || (Boolean(customOpen.value[idx]) && custom.length > 0)
}

const answeredCount = computed(() =>
  props.cards.reduce((acc, _c, idx) => acc + (hasSelection(idx) ? 1 : 0), 0),
)

async function dispatchSubmit(answer: string) {
  if (isReadonly.value) return
  if (props.submitHandler) {
    submitting.value = true
    try {
      await props.submitHandler(answer)
      submitted.value = true
      emit('submit', answer)
    } catch {
      submitted.value = false
    } finally {
      submitting.value = false
    }
    return
  }
  submitted.value = true
  emit('submit', answer)
}

function toggleOption(cardIdx: number, optIdx: number, multi: boolean) {
  if (isReadonly.value) return
  const card = formattedCards.value[cardIdx]
  if (!card) return

  if (!multi) {
    picked.value[cardIdx] = [optIdx]
    customOpen.value[cardIdx] = false
    if (!needsSubmitButton.value) {
      const opt = card.formattedOptions[optIdx]
      void dispatchSubmit(`[${optIdx + 1}] ${opt.label}`)
    }
    return
  }

  const cur = picked.value[cardIdx] || []
  picked.value[cardIdx] = cur.includes(optIdx)
    ? cur.filter((x) => x !== optIdx)
    : [...cur, optIdx].sort((a, b) => a - b)
}

function toggleCustom(cardIdx: number, multi: boolean) {
  if (isReadonly.value) return
  const next = !customOpen.value[cardIdx]
  customOpen.value[cardIdx] = next
  if (next && !multi) {
    picked.value[cardIdx] = []
  }
  if (next) {
    void nextTick(() => {
      const el = cardRoot.value?.querySelector<HTMLInputElement>(`[data-ask-custom="${cardIdx}"]`)
      el?.focus()
    })
  }
}

function submitSingleCustom(cardIdx: number) {
  if (isReadonly.value) return
  const text = (customText.value[cardIdx] || '').trim()
  if (!text) return
  void dispatchSubmit(text)
}

function submitAll() {
  if (isReadonly.value || answeredCount.value === 0) return
  const lines: string[] = []
  formattedCards.value.forEach((card, idx) => {
    const sel = picked.value[idx] || []
    const answers = sel
      .map((oi) => {
        const opt = card.formattedOptions[oi]
        return opt ? `[${oi + 1}] ${opt.label}` : ''
      })
      .filter(Boolean)
    const custom = customOpen.value[idx] ? (customText.value[idx] || '').trim() : ''
    if (custom) answers.push(custom)
    if (answers.length === 0) return

    const title = card.header || card.question || tr("问题 {0}", [idx + 1])
    if (formattedCards.value.length === 1) {
      lines.push(`${title}：${answers.join('、')}`)
    } else {
      lines.push(`${idx + 1}. ${title}\n   → ${answers.join('、')}`)
    }
  })
  if (lines.length === 0) return
  void dispatchSubmit(lines.join('\n'))
}
</script>

<template>
  <div
    v-if="formattedCards.length"
    ref="cardRoot"
    class="ask-wrap"
    :class="{ readonly: answered || submitted }"
    :data-shortcut-pending="!isReadonly ? '' : undefined"
    :tabindex="!isReadonly ? -1 : undefined"
  >
    <div v-if="answered || submitted || triggeredByName || readOnly" class="ask-meta-row">
      <div v-if="answered || submitted" class="ask-status-bar">
        <CheckCircle2 :size="13" />
        <span>{{ submitted ? tr("已提交选择") : tr("已回复此问题") }}</span>
      </div>
      <span v-if="triggeredByName" class="ask-trigger-pill">
        {{ tr('由 {0} 触发的提问', [triggeredByName]) }}
      </span>
      <span v-if="readOnly && !answered && !submitted" class="ask-readonly-pill">
        {{ tr('仅查看') }}
      </span>
    </div>

    <div v-for="(card, idx) in formattedCards" :key="idx" class="ask-card">
      <div class="ask-card-top">
        <span v-if="formattedCards.length > 1" class="ask-step-badge mono">
          {{ idx + 1 }}/{{ formattedCards.length }}
        </span>
        <span v-if="card.header" class="ask-header">{{ card.header }}</span>
        <span v-if="card.multiSelect" class="ask-multi-pill">{{ tr("可多选") }}</span>
      </div>

      <div v-if="card.question && hasMathDelimiters(card.question)" class="ask-question math-text" v-html="renderMathText(card.question)" />
      <div v-else-if="card.question" class="ask-question">{{ card.question }}</div>

      <div class="ask-options">
        <button
          v-for="(opt, optIdx) in card.formattedOptions"
          :key="`${idx}-${optIdx}`"
          type="button"
          class="ask-opt"
          :class="{
            selected: (picked[idx] || []).includes(optIdx),
            recommended: opt.recommended,
          }"
          :disabled="isReadonly"
          @click="toggleOption(idx, optIdx, card.multiSelect)"
        >
          <span class="opt-check" :class="{ radio: !card.multiSelect }">
            <Check v-if="(picked[idx] || []).includes(optIdx)" :size="11.5" />
            <span v-else class="opt-num mono">{{ optIdx + 1 }}</span>
          </span>
          <span class="opt-text">
            <span class="opt-label-row">
              <span v-if="hasMathDelimiters(opt.label)" class="opt-label math-text" v-html="renderMathText(opt.label)" />
              <span v-else class="opt-label">{{ opt.label }}</span>
              <span v-if="opt.recommended" class="opt-rec-pill">{{ tr("推荐") }}</span>
            </span>
            <span v-if="opt.description && hasMathDelimiters(opt.description)" class="opt-desc math-text" v-html="renderMathText(opt.description)" />
            <span v-else-if="opt.description" class="opt-desc">{{ opt.description }}</span>
          </span>
        </button>

        <template v-if="!isReadonly">
          <button
            type="button"
            class="ask-opt ask-opt-custom"
            :class="{ selected: customOpen[idx] }"
            @click="toggleCustom(idx, card.multiSelect)"
          >
            <span class="opt-check" :class="{ radio: !card.multiSelect }">
              <MessageSquarePlus :size="11.5" />
            </span>
            <span class="opt-text">
              <span class="opt-label">{{ tr("其他 / 自定义输入") }}</span>
            </span>
          </button>

          <div v-if="customOpen[idx]" class="ask-custom-box">
            <input
              v-model="customText[idx]"
              :data-ask-custom="idx"
              type="text"
              class="ask-custom-input"
              :placeholder="tr('输入你的自定义想法或补充说明…')"
              @keydown.enter="handleEnterKey($event, () => (needsSubmitButton ? submitAll() : submitSingleCustom(idx)), { prevent: true })"
            />
            <button
              v-if="!needsSubmitButton"
              type="button"
              class="ask-custom-send"
              :disabled="!(customText[idx] || '').trim()"
              @click="submitSingleCustom(idx)"
            >
              <Send :size="12" />
              <span>{{ tr("发送") }}</span>
            </button>
          </div>
        </template>
      </div>
    </div>

    <div v-if="!(submitted || answered || disabled) && needsSubmitButton" class="ask-footer">
      <span v-if="formattedCards.length > 1" class="ask-progress mono"> {{ tr("已选") }} {{ answeredCount }} / {{ formattedCards.length }}
      </span>
      <button
        type="button"
        class="btn btn-primary btn-sm ask-submit-btn"
        :disabled="answeredCount === 0 || submitting"
        @click="submitAll"
      >
        <Send :size="12" />
        <span>{{ submitting ? tr("提交中…") : tr("确认提交选择") }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.ask-wrap {
  margin-top: 10px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.ask-wrap.readonly {
  opacity: 0.86;
}
.ask-meta-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.ask-trigger-pill,
.ask-readonly-pill {
  display: inline-flex;
  align-items: center;
  padding: 2px 9px;
  border-radius: var(--radius-pill);
  font-size: 11px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}
.ask-readonly-pill {
  background: color-mix(in srgb, var(--ink-muted) 12%, transparent);
}
.ask-status-bar {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  align-self: flex-start;
  padding: 2px 9px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--success);
  background: color-mix(in srgb, var(--success) 10%, transparent);
  border: 1px solid color-mix(in srgb, var(--success) 24%, transparent);
}
.ask-card {
  padding: 13px 15px;
  border-radius: var(--radius-md);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  background: var(--glass-bg-elevated);
  box-shadow: var(--glass-shadow-sm);
}
.ask-card-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 5px;
}
.ask-card-top:empty {
  display: none;
}
.ask-step-badge {
  font-size: 10.5px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 5px;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color) 24%, transparent);
}
.ask-header {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--accent-color);
}
.ask-multi-pill {
  margin-left: auto;
  font-size: 10.5px;
  padding: 1px 6px;
  border-radius: 5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  background: var(--glass-inline-code-bg);
  border: 1px solid var(--glass-inline-code-border);
}
.ask-question {
  font-size: 13.5px;
  font-weight: 600;
  line-height: 1.5;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  margin-bottom: 10px;
}
.ask-options {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.ask-opt {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  text-align: left;
  padding: 9px 12px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border-strong);
  border-top-color: var(--glass-command-rim-light);
  border-bottom-color: var(--glass-command-rim-shade);
  background: var(--glass-bg-subtle);
  box-shadow: var(--glass-command-shadow);
  transition: border-color 140ms var(--ease-out), background 140ms var(--ease-out), box-shadow 140ms var(--ease-out);
}
.ask-opt:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--accent-color) 46%, var(--glass-border-strong));
  background: var(--glass-bg-elevated);
  box-shadow: var(--glass-command-shadow-hover);
}
.ask-opt:disabled {
  cursor: default;
}
.ask-opt.selected {
  border-color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 11%, var(--glass-bg-elevated));
}
.ask-opt.recommended:not(.selected) {
  border-color: color-mix(in srgb, var(--accent-color) 32%, var(--glass-border-strong));
}
.ask-opt-custom {
  border-style: dashed;
}
.opt-check {
  width: 18px;
  height: 18px;
  margin-top: 1px;
  border-radius: 5px;
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-elevated);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.opt-check.radio {
  border-radius: 50%;
}
.ask-opt.selected .opt-check {
  border-color: var(--accent-solid);
  background: var(--accent-solid);
  color: #fff;
}
.opt-num {
  font-size: 10.5px;
  font-weight: 600;
  line-height: 1;
}
.opt-text {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  flex: 1;
}
.opt-label-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.opt-label {
  font-size: 13px;
  font-weight: 600;
  line-height: 1.45;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  word-break: break-word;
}
.opt-rec-pill {
  flex-shrink: 0;
  font-size: 10.5px;
  font-weight: 600;
  padding: 0.5px 6px;
  border-radius: var(--radius-pill);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color) 28%, transparent);
}
.opt-desc {
  font-size: 12px;
  line-height: 1.5;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  word-break: break-word;
}
.ask-custom-box {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 2px;
}
.ask-custom-input {
  flex: 1;
  min-width: 0;
  height: 34px;
  padding: 0 11px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-elevated);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 13px;
  outline: none;
  transition: border-color 140ms var(--ease-out);
}
.ask-custom-input:focus {
  border-color: var(--accent-color);
}
.ask-custom-send {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 34px;
  padding: 0 12px;
  border-radius: var(--radius-sm);
  background: var(--accent-solid);
  color: #fff;
  font-size: 12.5px;
  font-weight: 600;
  flex-shrink: 0;
}
.ask-custom-send:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.ask-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 10px;
}
.ask-progress {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ask-submit-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.ask-submit-btn:disabled {
  opacity: 0.48;
  cursor: not-allowed;
}
</style>
