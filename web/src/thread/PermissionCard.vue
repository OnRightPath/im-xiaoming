<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { ChevronDown, ChevronRight, ShieldAlert, ShieldCheck, ShieldOff } from 'lucide-vue-next'
import { dispatchCommand } from '@/kernel/protocol'
import type { PermissionView } from '@/kernel/types'

const props = defineProps<{
  permission: PermissionView
  threadId: string
  turnId: string
}>()

const showInput = ref(false)
const pending = ref(false)
const error = ref('')
const files = ref<string[]>([])
const history = ref(false)
const query = ref('')
const project = computed(() => {
  const { kind, toolCallId, rawInput } = props.permission
  if (kind !== 'project.export' || toolCallId || !rawInput || typeof rawInput !== 'object') return
  const input = rawInput as { files?: string[], historyPairs?: number, target?: { remote?: string, image: string, hosts?: string[] } }
  if (Array.isArray(input.files)) return { files: input.files, pairs: input.historyPairs || 0, target: input.target }
})
const matches = computed(() => {
  const search = query.value.trim().toLowerCase()
  return (project.value?.files || []).filter(name => name.toLowerCase().includes(search))
})
watch(() => props.permission.requestId, () => {
  files.value = []
  history.value = pending.value = false
  query.value = error.value = ''
  showInput.value = false
})
const formattedInput = computed(() => {
  if (project.value) return props.permission.project ? JSON.stringify(props.permission.project, null, 2) : ''
  const raw = props.permission.rawInput
  if (raw === undefined || raw === null) return ''
  if (typeof raw === 'string') return raw
  try {
    return JSON.stringify(raw, null, 2)
  } catch {
    return String(raw)
  }
})

async function decide(optionId: string) {
  if (pending.value) return
  pending.value = true
  error.value = ''
  try {
    await dispatchCommand('thread.permission.decide', {
      threadId: props.threadId,
      turnId: props.turnId,
      requestId: props.permission.requestId,
      optionId,
      ...(project.value && optionId === 'allow_once'
        ? { project: { files: [...files.value], history: history.value } }
        : {}),
    })
  } catch {
    error.value = tr('审批提交失败，请重试')
    pending.value = false
  }
}
</script>

<template>
  <div
    class="perm-card"
    :class="permission.status"
    :data-shortcut-pending="permission.status === 'pending' ? '' : undefined"
    :tabindex="permission.status === 'pending' ? -1 : undefined"
  >
    <div class="perm-head">
      <ShieldAlert v-if="permission.status === 'pending'" :size="15" class="ic-warn" />
      <ShieldCheck v-else-if="permission.status === 'approved'" :size="15" class="ic-ok" />
      <ShieldOff v-else :size="15" class="ic-deny" />
      <span class="perm-title">{{ permission.title || tr("PolicyGate 权限审批") }}</span>
      <button
        v-if="formattedInput"
        type="button"
        class="perm-detail-btn"
        @click="showInput = !showInput"
      >
        <ChevronDown v-if="showInput" :size="12" />
        <ChevronRight v-else :size="12" />
        <span>{{ tr("参数") }}</span>
      </button>
      <span class="pill" :class="permission.status === 'pending' ? 'pill-warn' : permission.status === 'approved' ? 'pill-success' : ''">
        {{ permission.status === 'pending' ? tr("待裁决") : permission.status === 'approved' ? tr("已放行") : tr("已拦截") }}
      </span>
    </div>
    <fieldset v-if="project && permission.status === 'pending'" class="project-export" :disabled="pending">
      <legend>{{ tr("默认只发送当前消息。勾选后才会附带文件和历史。") }}</legend>
      <div v-if="project.target" class="project-target">
        {{ project.target.remote ? tr('远程 · {0}', [project.target.remote]) : tr('本机容器') }}
        · {{ project.target.hosts?.join(' · ') || tr('已断网') }}
        · {{ tr('镜像') }} <code>{{ project.target.image.replace(/^sha256:/, '').slice(0, 12) }}</code>
      </div>
      <label v-if="project.pairs">
        <input v-model="history" type="checkbox">
        {{ tr("附带该代理获准的最近对话") }} ({{ project.pairs }})
      </label>
      <details v-if="project.files.length">
        <summary>{{ tr("选择文件") }} · {{ files.length }} / {{ project.files.length }}</summary>
        <div class="project-filter">
          <input v-model="query" type="search" class="field" :aria-label="tr('筛选文件')" :placeholder="tr('筛选文件')">
          <button type="button" class="btn btn-sm" @click="files = [...new Set([...files, ...matches])]">{{ tr("全选匹配项") }}</button>
          <button type="button" class="btn btn-sm" @click="files = []">{{ tr("清空") }}</button>
        </div>
        <div class="project-files mono">
          <label v-for="name in matches" :key="name">
            <input v-model="files" type="checkbox" :value="name">
            <bdi>{{ name }}</bdi>
          </label>
        </div>
      </details>
    </fieldset>
    <p v-else-if="permission.status === 'pending'" class="perm-summary">{{ tr("请确认操作范围及影响，再选择是否允许。") }}</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-if="pending && permission.status === 'pending'" role="status">{{ tr("正在提交…") }}</p>
    <pre v-if="showInput && formattedInput" class="perm-raw mono">{{ formattedInput }}</pre>
    <div v-if="permission.status === 'pending'" class="perm-actions">
      <button
        v-for="opt in permission.options"
        :key="opt.optionId"
        :disabled="pending"
        type="button"
        class="btn btn-sm"
        :class="opt.optionId.startsWith('reject') ? 'btn-danger' : 'btn-primary'"
        @click="decide(opt.optionId)"
      >
        {{ opt.name }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.project-export {
  min-width: 0;
  margin: 8px 0;
  padding: 0;
  border: 0;
  font-size: 12px;
}
.project-export legend { color: var(--ink-muted); margin-bottom: 6px; }
.project-target { overflow-wrap: anywhere; line-height: 1.6; margin: 2px 0 6px; }
.project-export summary { cursor: pointer; padding: 6px 0; }
.project-filter, .project-export label {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 0;
  overflow-wrap: anywhere;
}
.project-filter { flex-wrap: wrap; }
.project-filter input { flex: 1; min-width: 90px; }
.project-files { max-height: 180px; overflow: auto; }
.project-files input { flex-shrink: 0; }
@media (pointer: coarse) {
  .project-export label, .project-export summary, .project-filter .btn { min-height: 44px; }
  .project-export summary { line-height: 32px; }
}
.perm-card {
  margin: 10px 0;
  padding: 11px 14px;
  border-radius: var(--radius-md);
  border: 1px solid var(--glass-border-strong);
  border-top-color: var(--glass-command-rim-light);
  border-bottom-color: var(--glass-command-rim-shade);
  background: var(--glass-bg-subtle);
  box-shadow: var(--glass-command-shadow);
}
.perm-card.pending {
  border-left: 3px solid var(--warn);
}
.perm-head {
  display: flex;
  align-items: center;
  gap: 8px;
}
.perm-title {
  flex: 1;
  font-size: 13px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.perm-detail-btn {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  font-size: 11.5px;
  color: var(--ink-muted);
  padding: 2px 6px;
  border-radius: var(--radius-sm);
}
.perm-detail-btn:hover {
  background: var(--bg-hover);
  color: var(--ink-primary);
}
.perm-raw {
  margin: 8px 0 0;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--bg-code);
  border: 1px solid var(--glass-border);
  font-size: 11.5px;
  max-height: 180px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
.ic-warn { color: var(--warn); }
.ic-ok { color: var(--success); }
.ic-deny { color: var(--danger); }
.perm-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 10px;
}
</style>
