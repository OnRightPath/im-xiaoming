<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Check, ChevronLeft, ChevronRight, RefreshCw, RotateCcw, ShieldCheck, X } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import { dispatchCommand } from '@/kernel/protocol'
import type { PatchReview } from '@/kernel/types'
import { computeLineDiff } from '@/pointing/inlineDiff'
import { extractErrorMessage } from '@/utils/errorMessage'

interface Image { text: string; mode: number }
interface Edit { path: string; before: Image | null; after: Image | null }
interface Result { review: PatchReview; edits?: Edit[]; conflict?: boolean }
const props = defineProps<{ review: PatchReview; threadId: string; turnId: string; workspaceId: string; readOnly?: boolean; ownerUserId?: number }>()
defineEmits<{ close: [] }>()
const status = ref(props.review.status)
const edits = shallowRef<Edit[]>([])
const selected = ref(0)
const busy = ref(false)
const error = ref('')
const conflict = ref(false)
const current = computed(() => edits.value[selected.value])
const recovery = computed(() => ['applying', 'reverting'].includes(status.value))
const closed = computed(() => ['rejected', 'reverted'].includes(status.value))
const canWrite = computed(() => edits.value.length > 0 && !busy.value && !error.value && !conflict.value)
const labels: Record<string, string> = {
  pending: tr('待审阅'), applied: tr('已应用'), rejected: tr('已拒绝'), reverted: tr('已回滚'),
  applying: tr('写入未完成'), reverting: tr('回滚未完成'),
}
const chunks = computed(() => {
  const file = current.value
  if (!file) return []
  const lines = computeLineDiff(file.before?.text ?? '', file.after?.text ?? '').lines
  const groups = []
  for (let i = 0; i < lines.length; i += 80) groups.push(lines.slice(i, i + 80))
  return groups
})
function mode(image: Image | null) {
  return image ? image.mode.toString(8).padStart(3, '0') : '—'
}
let generation = 0
async function request(action: 'preview' | 'accept' | 'reject' | 'rollback') {
  if (busy.value || (props.readOnly && action !== 'preview')) return
  const version = ++generation
  const { workspaceId, threadId, turnId, ownerUserId, review: { id, digest } } = props
  busy.value = true
  error.value = ''
  try {
    const result = await dispatchCommand<Result>('workspace.patch', {
      workspaceId,
      threadId,
      turnId,
      id,
      digest,
      action,
      ...(ownerUserId ? { ownerUserId } : {}),
    })
    if (version !== generation || result.review.id !== id || result.review.digest !== digest) return
    status.value = result.review.status
    if (action === 'preview') {
      edits.value = result.edits ?? []
      conflict.value = Boolean(result.conflict)
    }
    if (closed.value) edits.value = []
  } catch (e: unknown) {
    if (version === generation) error.value = extractErrorMessage(e, tr('操作失败'))
  } finally {
    if (version === generation) busy.value = false
  }
}
watch(() => [props.workspaceId, props.threadId, props.turnId, props.review.id, props.review.status], () => {
  generation++
  busy.value = false
  error.value = ''
  edits.value = []
  selected.value = 0
  status.value = props.review.status
  if (!closed.value) void request('preview')
}, { immediate: true })
onBeforeUnmount(() => { generation++ })
</script>

<template>
  <section class="patch" :aria-label="tr('隔离副本审阅')">
    <header>
      <ShieldCheck :size="18" />
      <strong>{{ tr('隔离副本') }} · {{ labels[status] }}</strong>
      <span class="space" />
      <button v-if="!closed" type="button" class="btn" :aria-label="tr('刷新')" :disabled="busy" @click="request('preview')"><RefreshCw :size="15" /></button>
      <button type="button" class="btn" :aria-label="tr('关闭')" @click="$emit('close')"><X :size="16" /></button>
    </header>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-else-if="conflict && !closed" role="alert">{{ tr('项目已变化。请检查本地文件并重新生成补丁。') }}</p>
    <p v-else-if="recovery" role="alert">{{ tr('操作中断。回滚将恢复这份补丁涉及的文件。') }}</p>
    <p v-else-if="status === 'applied'">{{ tr('已写入项目。回滚仅影响这份补丁。') }}</p>
    <p v-else-if="closed">{{ labels[status] }}</p>
    <p v-else>{{ tr('确认后写入全部 {0} 个文件', [review.count]) }} · {{ new Date(review.expires).toLocaleString() }} {{ tr('到期') }}</p>
    <template v-if="current">
      <nav>
        <button class="btn" type="button" :aria-label="tr('上一个文件')" :disabled="!selected" @click="selected--"><ChevronLeft :size="16" /></button>
        <select v-model="selected" :aria-label="tr('变更文件')">
          <option v-for="(entry, index) in edits" :key="entry.path" :value="index">{{ index + 1 }}/{{ edits.length }} · {{ entry.path }}</option>
        </select>
        <button class="btn" type="button" :aria-label="tr('下一个文件')" :disabled="selected === edits.length - 1" @click="selected++"><ChevronRight :size="16" /></button>
      </nav>
      <div class="filename mono">{{ current.path }} · {{ mode(current.before) }} → {{ mode(current.after) }}</div>
      <div :key="current.path" class="lines mono" tabindex="0">
        <div v-for="(chunk, i) in chunks" :key="i" class="chunk">
          <div v-for="(line, j) in chunk" :key="j" :class="line.kind"><span>{{ line.kind === 'add' ? '+' : line.kind === 'del' ? '−' : ' ' }}</span>{{ line.text }}</div>
        </div>
      </div>
    </template>
    <footer v-if="!closed && !readOnly">
      <template v-if="status === 'pending'">
        <button class="btn" type="button" :disabled="busy" @click="request('reject')">{{ tr('拒绝') }}</button>
        <button class="btn accept" type="button" :disabled="!canWrite" @click="request('accept')"><Check :size="17" />{{ tr('接受全部变更') }}</button>
      </template>
      <button v-else class="btn" type="button" :disabled="!canWrite" @click="request('rollback')"><RotateCcw :size="16" />{{ tr('回滚这份补丁') }}</button>
    </footer>
  </section>
</template>

<style scoped>
.patch { display:flex; flex-direction:column; gap:8px; height:100%; min-height:0; min-width:0; padding:12px; font-size:13px; }
header, nav, footer { display:flex; gap:6px; align-items:center; flex-wrap:wrap; }
nav { flex-wrap:nowrap; }
.space, select { flex:1; min-width:0; }
select, button { min-height:44px; }
select { color:var(--ink-primary); background:var(--glass-bg-subtle); border:1px solid var(--glass-border); border-radius:var(--radius-md); }
button { min-width:44px; }
p, .filename { margin:0; color:var(--ink-muted); overflow-wrap:anywhere; }
p[role="alert"] { color:var(--danger); }
.lines { overflow:auto; flex:1; min-height:0; border:1px solid var(--glass-border); border-radius:var(--radius-md); line-height:1.65; font-size:12px; white-space:pre-wrap; overflow-wrap:anywhere; tab-size:2; }
.lines span { display:inline-block; width:2em; text-align:center; user-select:none; }
.chunk { content-visibility:auto; contain-intrinsic-size:auto 1584px; }
.add, .accept { background:var(--success-soft); color:var(--success); }
.accept { border-color:var(--success); }
.del { background:var(--danger-soft); color:var(--danger); }
footer { justify-content:flex-end; }
</style>
