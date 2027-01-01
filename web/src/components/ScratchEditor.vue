<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { t } from '@/i18n'
import type { ScratchView } from '@/kernel/types'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'
import { isImeComposingEvent } from '@/utils/imeGuard'

const props = defineProps<{ item: ScratchView }>()
const emit = defineEmits<{ done: [] }>()
const scratch = useScratchStore()
const studio = useStudioStore()
const epoch = studio.sessionEpoch
const id = props.item.id
const resume = !!scratch.edits[id]
scratch.edits[id] ??= { base: { ...props.item }, title: props.item.title || '', content: props.item.content }
const fields = scratch.edits[id]
const body = ref<HTMLTextAreaElement>()
const saving = ref(false)
const error = ref('')
let mounted = true

async function finish() {
  if (saving.value || epoch !== studio.sessionEpoch || !scratch.edits[id]) return
  const title = fields.title.trim()
  const content = fields.content.trim()
  const { base } = fields
  const patch = {
    ...(title !== (base.title || '').trim() && title !== (props.item.title || '') ? { title } : {}),
    ...(content !== base.content.trim() && content !== props.item.content ? { content } : {}),
  }
  const current = props.item
  if ((patch.title !== undefined && (base.title || '') !== (current.title || '')) ||
      (patch.content !== undefined && base.content !== current.content)) {
    error.value = t('另一端已修改，草稿已保留。请核对最新内容')
    studio.setError(error.value)
    return
  }
  if (!(patch.title ?? current.title) && !(patch.content ?? current.content)) {
    error.value = t('随记不能为空')
    return
  }
  saving.value = true
  try {
    if (Object.keys(patch).length) await scratch.updateScratch(id, patch, current.version)
    if (epoch !== studio.sessionEpoch) return
    if (fields.title.trim() === title && fields.content.trim() === content) {
      delete scratch.edits[id]
      if (mounted) emit('done')
    }
  } catch (cause) {
    if (epoch === studio.sessionEpoch) {
      error.value = (cause as { status?: number })?.status === 409
        ? t('另一端已修改，草稿已保留。请核对最新内容') : t('保存失败')
      studio.setError(error.value)
    }
  } finally {
    saving.value = false
  }
}
function reviewLatest() {
  const current = props.item
  if (fields.title === (fields.base.title || '')) fields.title = current.title || ''
  if (fields.content === fields.base.content) fields.content = current.content
  fields.base = { ...current }
  error.value = ''
}

function cancel() {
  if (saving.value) return
  delete scratch.edits[id]
  emit('done')
}
function blur(e: FocusEvent) {
  if (!(e.currentTarget as HTMLElement).contains(e.relatedTarget as Node | null)) void finish()
}
function shortcut(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Escape' || (e.key === 'Enter' && (e.ctrlKey || e.metaKey))) {
    e.preventDefault()
    e.stopPropagation()
    if (e.key === 'Escape') cancel()
    else void finish()
  }
}
onMounted(() => {
  if (!resume) void nextTick(() => body.value?.focus())
})
onBeforeUnmount(() => {
  mounted = false
  void finish()
})
</script>

<template>
  <div class="scratch-edit" @keydown="shortcut" @focusout="blur">
    <input v-model="fields.title" :placeholder="t('标题（可选）…')" :readonly="saving" />
    <textarea ref="body" v-model="fields.content" rows="3" :aria-label="t('随记输入框')" :readonly="saving" />
    <div v-if="error && item.version !== fields.base.version">
      <p>{{ item.title }} {{ item.content }}</p>
      <button type="button" @mousedown.prevent @click="reviewLatest">{{ t('已核对，继续编辑') }}</button>
    </div>
    <footer>
      <span role="alert">{{ error }}</span>
      <button type="button" class="btn btn-ghost btn-sm" :disabled="saving" @mousedown.prevent @click="cancel">{{ t('取消') }}</button>
      <button type="button" class="btn btn-primary btn-sm" :disabled="saving" @click="finish">{{ t('完成') }}</button>
    </footer>
  </div>
</template>

<style scoped>
.scratch-edit { display: grid; gap: 6px; min-width: 0; }
input, textarea {
  width: 100%; border: 1px solid var(--glass-border-strong); border-radius: var(--radius-sm);
  background: var(--glass-frosted-card-bg); color: var(--ink-primary); padding: 7px 10px;
  font: inherit; line-height: 1.5;
}
textarea { resize: vertical; }
footer span { margin-right: auto; }
footer { display: flex; gap: 6px; align-items: center; justify-content: space-between; color: var(--danger); }
@media (max-width: 768px) { input, textarea { font-size: 16px; } }
</style>
