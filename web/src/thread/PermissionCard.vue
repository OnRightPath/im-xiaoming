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
  ownerUserId?: number
  shared?: boolean
  triggeredByName?: string
  readOnly?: boolean
}>()

const effectiveTriggeredBy = computed(() =>
  props.permission.triggeredByName || props.triggeredByName || '',
)
const showAttribution = computed(() =>
  Boolean(
    (props.shared || effectiveTriggeredBy.value || props.permission.resolvedByName) &&
      (effectiveTriggeredBy.value || props.permission.resolvedByName),
  ),
)

const showInput = ref(false)
const pending = ref(false)
const error = ref('')
const files = ref<string[]>([])
const history = ref(false)
const confirmed = ref(false)
const access = computed(() => {
  const { kind, toolCallId, rawInput } = props.permission
  if (kind !== 'project.access' || toolCallId || !rawInput || typeof rawInput !== 'object') return
  return rawInput as { agent?: string, root: string, trees: boolean, target: { remote: string, hosts?: string[], image: string, memoryMiB: number } }
})
function grantsDirectory(option: string) {
  return access.value && (option === 'direct' || option === 'worktree' || option.startsWith('resume-'))
}
function requiresConsent(option: string) {
  return grantsDirectory(option) && !confirmed.value
}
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
  confirmed.value = false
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
  if (props.readOnly || pending.value || requiresConsent(optionId)) return
  pending.value = true
  error.value = ''
  try {
    await dispatchCommand('thread.permission.decide', {
      ...(props.ownerUserId ? { ownerUserId: props.ownerUserId } : {}),
      threadId: props.threadId,
      turnId: props.turnId,
      requestId: props.permission.requestId,
      optionId: grantsDirectory(optionId) && history.value ? optionId + '+history' : optionId,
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
      <span class="perm-title">{{ access?.agent ? tr('{0} · 选择项目访问范围', [access.agent]) : permission.title || tr("PolicyGate 权限审批") }}</span>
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
    <div v-if="showAttribution" class="perm-attribution">
      <span v-if="effectiveTriggeredBy" class="perm-attr-chip">{{ tr('由 {0} 触发', [effectiveTriggeredBy]) }}</span>
      <span v-if="permission.resolvedByName && permission.status !== 'pending'" class="perm-attr-chip">
        {{ permission.status === 'approved' ? tr('由 {0} 放行', [permission.resolvedByName]) : tr('由 {0} 拦截', [permission.resolvedByName]) }}
      </span>
    </div>
    <fieldset v-if="access && permission.status === 'pending'" class="project-export" :disabled="pending">
      <legend>KVM · {{ access.target.remote }} · {{ access.target.memoryMiB }} MiB</legend>
      <div class="project-target">
        <bdi>{{ access.root }}</bdi><br>
        {{ access.target.hosts?.join(' · ') || tr('已断网') }} · {{ tr('镜像') }} {{ access.target.image.replace(/^sha256:/, '').slice(0, 12) }}
      </div>
      <p>{{ tr('直写会立即修改或删除宿主文件。目录内的 .env、忽略文件和未跟踪文件都可被读取，部分快照无法恢复。') }}</p>
      <p v-if="access.trees">{{ tr('独立工作树从 HEAD 创建，不含未提交的改动。确认合入后才会修改主项目。') }}</p>
      <label>
        <input v-model="confirmed" type="checkbox">
        {{ tr('允许本对话持续读写所选目录，直到撤销。默认不发送历史。') }}
      </label>
      <label>
        <input v-model="history" type="checkbox">
        {{ tr('持续授权时附带本次授权下同一代理最近 6 轮对话') }}
      </label>
    </fieldset>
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
    <p v-else-if="!access && permission.status === 'pending'" class="perm-summary">{{ tr("请确认操作范围及影响，再选择是否允许。") }}</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-if="pending && permission.status === 'pending'" role="status">{{ tr("正在提交…") }}</p>
    <pre v-if="showInput && formattedInput" class="perm-raw mono">{{ formattedInput }}</pre>
    <div v-if="permission.status === 'pending' && readOnly" class="perm-readonly-note">
      {{ tr('仅查看模式，无法审批') }}
    </div>
    <div v-else-if="permission.status === 'pending'" class="perm-actions">
      <button
        v-for="opt in permission.options"
        :key="opt.optionId"
        :disabled="pending || requiresConsent(opt.optionId)"
        type="button"
        class="btn btn-sm"
        :class="opt.optionId.startsWith('reject') ? 'btn-danger' : 'btn-primary'"
        @click="decide(opt.optionId)"
      >
        {{ access && opt.optionId.startsWith('resume-') ? tr('重新授权工作树 {0}', [opt.optionId.slice(7, 15)]) : access ? tr(opt.name) : opt.name }}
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
  .project-export label, .project-export summary, .project-filter .btn, .perm-actions .btn { min-height: 44px; }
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
.perm-attribution {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 6px;
}
.perm-attr-chip {
  font-size: 11px;
  font-weight: 500;
  padding: 1px 8px;
  border-radius: var(--radius-pill);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}
.perm-readonly-note {
  margin-top: 8px;
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
</style>
