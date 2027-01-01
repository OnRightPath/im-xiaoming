<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t as tr } from '@/i18n'
import { apiGet } from '@/kernel/protocol'
import type { AgentTurnPayload, CommandPayload } from '@/kernel/types'
import type { AgendaAction, AgendaSlot } from '@/kernel/journal.generated'
import { useStudioStore } from '@/stores/studio'
import { localTime, localZone } from './planning'

const props = defineProps<{ slot: AgendaSlot; timezone: string }>()
const action = defineModel<AgendaAction>({ required: true })
const studio = useStudioStore()
action.value.workspaceId ??= ''
action.value.payload ??= action.value.executorKind === 'agent_turn' ? { sessionMode: 'new_thread' } : {}
watch(() => action.value.scheduleKind, kind => {
  if (kind === 'relative') action.value.anchor ||= props.slot.start || !props.slot.due ? 'start' : 'due'
  if (kind === 'cron') {
    action.value.cronExpr ||= '0 9 * * *'
    action.value.timezone ||= props.timezone || localZone
  }
  if (kind === 'interval') action.value.intervalSec ||= 3600
})
const agent = computed(() => action.value.payload as AgentTurnPayload)
const command = computed(() => action.value.payload as CommandPayload)
const kind = computed({
  get: () => action.value.executorKind === 'command' ? command.value.mode || 'shell' : action.value.executorKind,
  set: (value: string) => {
    action.value.executorKind = ['shell', 'workspace_snapshot'].includes(value) ? 'command' : value
    action.value.payload = value === 'agent_turn' ? { prompt: '', sessionMode: 'new_thread' } : { mode: value }
    action.value.watch = false
    action.value.timeoutSec = 600
    action.value.concurrencyPolicy = 'forbid'
  },
})
if (kind.value === 'agent_turn') agent.value.sessionMode ||= 'new_thread'
const runAt = computed({
  get: () => action.value.runAt ? localTime(new Date(action.value.runAt)) + ':' + String(new Date(action.value.runAt).getSeconds()).padStart(2, '0') : '',
  set: value => { action.value.runAt = value ? new Date(value).toISOString() : undefined },
})
const preview = ref('')
watch(() => [action.value.scheduleKind, action.value.runAt, action.value.intervalSec, action.value.cronExpr, action.value.timezone], (_, __, cleanup) => {
  preview.value = ''
  const config = action.value
  if (config.scheduleKind === 'relative') return
  const query = new URLSearchParams({
    scheduleKind: config.scheduleKind,
    timezone: config.timezone || localZone,
    intervalSec: String(config.intervalSec || 0),
    cronExpr: config.cronExpr || '',
    runAt: config.runAt || '',
  })
  let stale = false
  const timer = setTimeout(async () => {
    try {
      const response = await apiGet<{ nextRuns: string[] }>('/api/query/schedule/preview?' + query)
      if (!stale) {
        preview.value = response.nextRuns?.length
          ? tr('下次执行时间（本地）{0}', [response.nextRuns.map(value => new Date(value).toLocaleString()).join(' · ')])
          : tr('请选择未来的时间')
      }
    } catch (error) {
      if (!stale) preview.value = String(error)
    }
  }, 350)
  cleanup(() => { stale = true; clearTimeout(timer) })
}, { immediate: true })
</script>

<template>
  <div class="sch-job-editor">
    <div class="sch-pop-grid two">
      <label class="sch-pop-field">
        <span>{{ tr('执行方式') }}</span>
        <select v-model="kind">
          <option value="reminder">{{ tr('提醒我') }}</option>
          <option value="agent_turn">{{ tr('智能体') }}</option>
          <option value="workspace_snapshot">{{ tr('工作区 Git 快照') }}</option>
          <option value="shell">Shell</option>
        </select>
      </label>
      <label class="sch-pop-field">
        <span>{{ tr('动作名称') }}</span>
        <input v-model.trim="action.name" :placeholder="tr('默认使用事项标题')" />
      </label>
    </div>

    <label v-if="kind !== 'reminder'" class="sch-pop-field">
      <span>{{ tr('工作区') }}</span>
      <select v-model="action.workspaceId">
        <option value="">{{ kind === 'agent_turn' ? tr('默认工作区') : tr('工作区根目录') }}</option>
        <option v-for="ws in studio.projected.workspaces" :key="ws.id" :value="ws.id">{{ ws.name }}</option>
      </select>
    </label>

    <div class="sch-pop-grid two">
      <label class="sch-pop-field">
        <span>{{ tr('触发方式') }}</span>
        <select v-model="action.scheduleKind">
          <option value="relative">{{ tr('跟随事项时间') }}</option>
          <option value="cron">{{ tr('定期执行') }}</option>
          <option value="interval">{{ tr('固定间隔') }}</option>
          <option value="once">{{ tr('仅一次') }}</option>
        </select>
      </label>
      <template v-if="action.scheduleKind === 'relative'">
        <label class="sch-pop-field">
          <span>{{ tr('相对时间') }}</span>
          <select v-model="action.anchor">
            <option value="start">{{ tr('开始') }}</option>
            <option value="end">{{ tr('结束') }}</option>
            <option value="due">{{ tr('截止') }}</option>
          </select>
        </label>
      </template>
      <label v-else-if="action.scheduleKind === 'cron'" class="sch-pop-field">
        <span>{{ tr('Cron（分 时 日 月 周）') }}</span>
        <input v-model.trim="action.cronExpr" required list="sch-cron-examples" />
      </label>
      <label v-else-if="action.scheduleKind === 'interval'" class="sch-pop-field">
        <span>{{ tr('间隔秒数') }}</span>
        <input v-model.number="action.intervalSec" type="number" required min="60" max="31536000" />
      </label>
      <label v-else class="sch-pop-field">
        <span>{{ tr('本地时间') }}</span>
        <input v-model="runAt" type="datetime-local" step="1" required />
      </label>
    </div>

    <label v-if="action.scheduleKind === 'relative'" class="sch-pop-field">
      <span>{{ tr('偏移分钟，提前用负数') }}</span>
      <input v-model.number="action.offsetMinutes" type="number" min="-525600" max="525600" placeholder="0" list="sch-offsets" />
    </label>
    <label v-else-if="action.scheduleKind === 'cron'" class="sch-pop-field">
      <span>{{ tr('时区') }}</span>
      <input v-model.trim="action.timezone" required placeholder="Asia/Shanghai" />
    </label>

    <small v-if="action.scheduleKind === 'relative' && !slot[action.anchor as keyof AgendaSlot]" class="sch-error-inline">
      {{ tr('请补充对应的事项时间，否则动作将暂停。') }}
    </small>
    <small v-if="preview" class="sch-action-meta" aria-live="polite">{{ preview }}</small>

    <template v-if="kind === 'agent_turn'">
      <label class="sch-pop-field">
        <span>{{ tr('任务指令') }}</span>
        <textarea v-model.trim="agent.prompt" rows="3" required />
      </label>
      <label class="sch-check-inline">
        <input v-model="agent.autoApprove" type="checkbox" />
        {{ tr('自动允许本次工具请求，不授予永久权限') }}
      </label>
      <label class="sch-check-inline">
        <input v-model="action.watch" type="checkbox" @change="action.concurrencyPolicy = 'forbid'" />
        <span>{{ tr('持续关注，仅在发现变化时通知') }}</span>
      </label>
      <div class="sch-pop-grid two">
        <label class="sch-pop-field">
          <span>{{ tr('智能体') }}</span>
          <select v-model="agent.agentId" @change="agent.model = ''; agent.thinkingEffort = ''">
            <option :value="undefined">{{ tr('自动选择') }}</option>
            <option v-for="option in studio.agents.filter(candidate => candidate.enabled)" :key="option.id" :value="option.id">{{ option.name }}</option>
          </select>
        </label>
        <label class="sch-pop-field">
          <span>{{ tr('模型') }}</span>
          <input v-model.trim="agent.model" :placeholder="tr('使用默认模型')" />
        </label>
      </div>
    </template>

    <template v-else-if="kind !== 'reminder'">
      <label v-if="kind === 'shell'" class="sch-pop-field">
        <span>{{ tr('执行脚本') }}</span>
        <textarea v-model.trim="command.command" rows="3" required spellcheck="false" />
      </label>
      <label v-else class="sch-pop-field">
        <span>{{ tr('快照标签') }}</span>
        <input v-model.trim="command.snapshotLabel" />
      </label>
      <label class="sch-check-inline">
        <input v-model="command.onFailureAgent" type="checkbox" />
        <span>{{ tr('失败时由 AI 分析日志') }}</span>
      </label>
    </template>

    <details class="sch-adv-details">
      <summary>{{ tr('高级设置') }}</summary>
      <div class="sch-pop-grid two">
        <template v-if="kind === 'agent_turn'">
          <label class="sch-pop-field">
            <span>{{ tr('任务上下文') }}</span>
            <select v-model="agent.sessionMode" @change="action.concurrencyPolicy = 'forbid'">
              <option value="new_thread">{{ tr('每次独立运行') }}</option>
              <option value="reuse">{{ tr('沿用上次运行的上下文') }}</option>
            </select>
          </label>
          <label v-if="agent.sessionMode !== 'reuse'" class="sch-pop-field">
            <span>{{ tr('保留最近运行上下文数') }}</span>
            <input v-model.number="agent.keepRecentThreads" type="number" min="0" max="49" placeholder="0" />
          </label>
        </template>
        <label v-if="kind !== 'reminder'" class="sch-pop-field">
          <span>{{ tr('超时秒数') }}</span>
          <input v-model.number="action.timeoutSec" type="number" min="30" max="3600" required />
        </label>
        <label class="sch-pop-field">
          <span>{{ tr('重启后错过执行') }}</span>
          <select v-model="action.misfirePolicy">
            <option value="skip">{{ tr('跳过') }}</option>
            <option value="run_once">{{ tr('补跑一次') }}</option>
          </select>
        </label>
        <label class="sch-pop-field">
          <span>{{ tr('超期跳过分钟（0不限）') }}</span>
          <input v-model.number="action.graceMinutes" type="number" min="0" max="525600" placeholder="0" />
        </label>
        <label v-if="kind !== 'reminder' && !action.watch && agent.sessionMode !== 'reuse'" class="sch-check-inline">
          <input v-model="action.concurrencyPolicy" type="checkbox" true-value="allow" false-value="forbid" />
          <span>{{ tr('允许重叠执行') }}</span>
        </label>
      </div>
    </details>

    <datalist id="sch-offsets">
      <option value="-1440">{{ tr('提前一天') }}</option>
      <option value="-30">{{ tr('提前半小时') }}</option>
      <option value="0">{{ tr('准时') }}</option>
    </datalist>
    <datalist id="sch-cron-examples">
      <option value="0 9 * * *">{{ tr('每天 9 点') }}</option>
      <option value="0 9,17 * * *">{{ tr('每天 9 点和 17 点') }}</option>
      <option value="0 18 * * 1-5">{{ tr('工作日 18 点') }}</option>
      <option value="0 8 * * 1">{{ tr('周一 8 点') }}</option>
    </datalist>
  </div>
</template>
