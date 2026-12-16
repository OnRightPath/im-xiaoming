<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { t as tr } from '@/i18n'
import type { AgentTurnPayload, CommandPayload, ScheduledJob } from '@/kernel/types'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStudioStore } from '@/stores/studio'

const props = defineProps<{ job?: ScheduledJob }>()
const emit = defineEmits<{ close: [], saved: [id: string] }>()
const studio = useStudioStore()
const schedule = useScheduleStore()
const { job } = props
const agent = reactive<AgentTurnPayload>({
  agentId: studio.activeThread?.agentId || '', prompt: '', sessionMode: 'new_thread', keepRecentThreads: 0,
  ...(job?.executorKind === 'agent_turn' ? job.payload : {}),
})
const command = reactive<CommandPayload>({
  mode: 'shell', ...(job?.executorKind === 'command' ? job.payload : {}),
})
const kind = ref(job?.executorKind === 'command' ? command.mode || 'shell' : 'agent_turn')
const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
function localInput(timestamp: string) {
  const date = new Date(timestamp)
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 19)
}
const runAt = ref(job?.runAt ? localInput(job.runAt) : '')
const form = reactive({
  id: job?.id, name: job?.name ?? '', description: job?.description ?? '',
  workspaceId: job?.workspaceId ?? studio.activeWorkspaceId, enabled: job?.enabled ?? true,
  scheduleKind: job?.scheduleKind ?? 'cron', cronExpr: job?.cronExpr || '0 9 * * *',
  intervalSec: job?.intervalSec || 3600, timezone: job?.timezone || localZone,
  timeoutSec: job?.timeoutSec ?? 600, misfirePolicy: job?.misfirePolicy ?? 'skip',
  concurrencyPolicy: job?.concurrencyPolicy ?? 'forbid',
})
const error = ref('')
const saving = ref(false)
const preview = ref('')
const timing = computed(() => ({
  scheduleKind: form.scheduleKind,
  cronExpr: form.scheduleKind === 'cron' ? form.cronExpr : '',
  timezone: form.scheduleKind === 'cron' ? form.timezone : localZone,
  intervalSec: form.scheduleKind === 'interval' ? form.intervalSec : 0,
  runAt: form.scheduleKind === 'once' && runAt.value ? new Date(runAt.value).toISOString() : undefined,
}))
watch(timing, (value, _, cleanup) => {
  preview.value = ''
  let stale = false
  const timer = setTimeout(async () => {
    try {
      const next = await schedule.previewSchedule(value)
      if (!stale) preview.value = next.length
        ? tr('下次执行时间（本地）{0}', [next.map(t => new Date(t).toLocaleString()).join(' · ')])
        : tr('请选择未来的时间')
    } catch (err) {
      if (!stale) preview.value = String(err)
    }
  }, 350)
  cleanup(() => { stale = true; clearTimeout(timer) })
}, { immediate: true })

async function save() {
  if (saving.value) return
  saving.value = true
  error.value = ''
  try {
    const isAgent = kind.value === 'agent_turn'
    const original = job?.payload as AgentTurnPayload | undefined
    const keepThread = agent.sessionMode === 'reuse' && job?.workspaceId === form.workspaceId &&
      original?.agentId === agent.agentId && original?.model === agent.model
    const payload = isAgent
      ? { ...agent, threadId: keepThread ? original?.threadId : undefined }
      : { ...command, mode: kind.value, command: kind.value === 'shell' ? command.command : undefined }
    const saved = await schedule.upsertJob({
      ...form, ...timing.value, payload, executorKind: isAgent ? 'agent_turn' : 'command',
    })
    emit('saved', saved.id)
  } catch (err) {
    error.value = String(err)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <form class="card" @submit.prevent="save">
    <div class="row">
      <h2>{{ job ? tr('编辑任务') : tr('新建任务') }}</h2>
      <button type="button" @click="emit('close')">{{ tr('取消') }}</button>
    </div>
    <div class="grid">
      <label>{{ tr('任务名称') }}<input v-model.trim="form.name" required /></label>
      <label>{{ tr('工作区') }}
        <select v-model="form.workspaceId">
          <option value="">{{ kind === 'agent_turn' ? tr('默认工作区') : tr('工作区根目录') }}</option>
          <option v-for="ws in studio.projected.workspaces" :key="ws.id" :value="ws.id">{{ ws.name }}</option>
        </select>
      </label>
      <label>{{ tr('执行方式') }}
        <select v-model="kind">
          <option value="agent_turn">{{ tr('智能体') }}</option>
          <option value="workspace_snapshot">{{ tr('工作区 Git 快照') }}</option>
          <option value="shell">Shell</option>
        </select>
      </label>
    </div>
    <div v-if="kind === 'agent_turn'" class="grid agent-fields">
      <label>{{ tr('智能体') }}
        <select v-model="agent.agentId" @change="agent.model = ''; agent.thinkingEffort = ''">
          <option value="">{{ tr('自动选择') }}</option>
          <option v-for="a in studio.agents.filter(a => a.enabled)" :key="a.id" :value="a.id">{{ a.name }}</option>
        </select>
      </label>
      <label>{{ tr('模型') }}<input v-model.trim="agent.model" :placeholder="tr('使用默认模型')" /></label>
      <label>{{ tr('会话方式') }}
        <select v-model="agent.sessionMode">
          <option value="new_thread">{{ tr('每次新建对话') }}</option>
          <option value="reuse">{{ tr('复用任务专属对话') }}</option>
        </select>
      </label>
      <label v-if="agent.sessionMode === 'new_thread'">{{ tr('保留最近对话数（0 不归档）') }}
        <input v-model.number="agent.keepRecentThreads" type="number" min="0" max="49" required />
      </label>
    </div>
    <template v-if="kind === 'agent_turn'">
      <label>{{ tr('任务指令') }}<textarea v-model.trim="agent.prompt" rows="6" required /></label>
      <label class="check"><input v-model="agent.autoApprove" type="checkbox" />{{ tr('自动批准工具请求（默认拒绝需审批的操作）') }}</label>
    </template>
    <template v-else>
      <label v-if="kind === 'shell'">{{ tr('执行脚本') }}<textarea v-model.trim="command.command" rows="4" required spellcheck="false" /></label>
      <label v-else>{{ tr('快照标签') }}<input v-model.trim="command.snapshotLabel" />{{ tr('快照保存在本地 Git 仓库，请另行配置异地备份。') }}</label>
      <label class="check"><input v-model="command.onFailureAgent" type="checkbox" />{{ tr('失败时由 AI 分析日志（消耗额度）') }}</label>
    </template>
    <h3>{{ tr('执行时间') }}</h3>
    <div class="grid">
      <label>{{ tr('计划类型') }}
        <select v-model="form.scheduleKind">
          <option value="cron">Cron</option>
          <option value="interval">{{ tr('固定间隔') }}</option>
          <option value="once">{{ tr('仅一次') }}</option>
        </select>
      </label>
      <template v-if="form.scheduleKind === 'cron'">
        <label>{{ tr('分 时 日 月 周') }}<input v-model.trim="form.cronExpr" required list="cron-examples" /></label>
        <datalist id="cron-examples">
          <option value="0 9 * * *">{{ tr('每天 9 点') }}</option>
          <option value="0 18 * * 1-5">{{ tr('工作日 18 点') }}</option>
          <option value="0 8 * * 1">{{ tr('周一 8 点') }}</option>
        </datalist>
        <label>{{ tr('时区') }}<input v-model.trim="form.timezone" required placeholder="Asia/Shanghai" /></label>
      </template>
      <label v-else-if="form.scheduleKind === 'interval'">{{ tr('间隔秒数') }}<input v-model.number="form.intervalSec" type="number" required min="60" max="31536000" /></label>
      <label v-else>{{ tr('本地时间') }}<input v-model="runAt" type="datetime-local" step="1" required /></label>
    </div>
    <small aria-live="polite">{{ preview }}</small>
    <div class="grid">
      <label>{{ tr('超时秒数') }}<input v-model.number="form.timeoutSec" type="number" min="30" max="3600" required /></label>
      <label>{{ tr('重启后错过执行') }}
        <select v-model="form.misfirePolicy">
          <option value="skip">{{ tr('跳过') }}</option>
          <option value="run_once">{{ tr('补跑一次') }}</option>
        </select>
      </label>
    </div>
    <p v-if="error" role="alert" class="danger">{{ error }}</p>
    <div class="row">
      <label class="check"><input v-model="form.enabled" type="checkbox" />{{ tr('启用定时任务') }}</label>
      <button class="primary" :disabled="saving">{{ tr('保存任务') }}</button>
    </div>
  </form>
</template>

<style scoped>
.schedule-ui .agent-fields {
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 275px), 1fr));
  align-items: end;
}
</style>
