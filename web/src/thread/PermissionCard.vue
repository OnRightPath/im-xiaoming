<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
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
const formattedInput = computed(() => {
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
    })
  } catch {
    error.value = tr('审批提交失败，请重试')
    pending.value = false
  }
}
</script>

<template>
  <div class="perm-card" :class="permission.status">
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
    <p v-if="permission.status === 'pending'" class="perm-summary">{{ tr("请确认操作范围及影响，再选择是否允许。") }}</p>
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
