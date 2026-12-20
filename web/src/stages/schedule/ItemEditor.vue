<script setup lang="ts">
import { computed, ref } from 'vue'
import type { AgendaItem } from '@/kernel/journal.generated'
import { t as tr } from '@/i18n'
import { useStudioStore } from '@/stores/studio'
import { useScheduleStore } from '@/stores/scheduleStore'
import { newAction, parsePlan } from './planning'
import JobEditor from './JobEditor.vue'
import SlotFields from './SlotFields.vue'

const props = defineProps<{ draft: AgendaItem }>()
const emit = defineEmits<{ close: [], saved: [id: string] }>()
const item = ref<AgendaItem>(JSON.parse(JSON.stringify(props.draft)))
item.value.schedule.repeat ??= ''
item.value.schedule.every ??= 1
const studio = useStudioStore()
const schedule = useScheduleStore()
const error = ref('')
const parsed = computed(() => item.value.title !== props.draft.title ? parsePlan(item.value.title) : undefined)
const advanced = ref(Boolean(item.value.id || item.value.actions.length || item.value.schedule.repeat || item.value.schedule.slot.end || item.value.description))
const when = computed(() => item.value.schedule.slot.start || item.value.schedule.slot.due || '')
const ignoredTitle = ref('')
const automatic = computed(() => !advanced.value && !when.value && ignoredTitle.value !== item.value.title
  && /提醒我|^(今天|明天|后天|每天|每周|下周|本周|周[一二三四五六日天]|上午|下午|晚上|早上|\d{1,2}[:：])/.test(item.value.title)
  && parsed.value)
function showAdvanced() {
  if (automatic.value) useParsed()
  advanced.value = true
}
function setWhen(value: string) {
  const slot = item.value.schedule.slot
  if (slot.due) slot.due = value
  else slot.start = value
}
function changeDate(event: Event) {
  const date = (event.target as HTMLInputElement).value
  setWhen(date && date + when.value.slice(10))
}
function changeTime(event: Event) {
  const time = (event.target as HTMLInputElement).value
  setWhen(when.value.slice(0, 10) + (time ? 'T' + time : ''))
}
const addKind = ref('reminder')

function addAction() {
  const action = newAction(addKind.value, item.value.schedule.slot, studio.activeWorkspaceId)
  if (addKind.value === 'command') action.payload = { mode: 'shell' }
  item.value.actions.push(action)
}

function useParsed() {
  const plan = parsed.value
  if (!plan) return
  const form = item.value
  form.schedule.slot = plan.slot
  form.schedule.repeat = plan.repeat
  if (/提醒我/.test(form.title) && !form.actions.some(action => action.executorKind === 'reminder')) {
    form.actions.push(newAction('reminder', plan.slot))
  }
  form.title = plan.title
  if (form.actions.length || plan.repeat) advanced.value = true
}

async function save() {
  if (automatic.value) useParsed()
  error.value = ''
  try {
    const draft = JSON.parse(JSON.stringify(item.value, (key, value) =>
      value === '' && ['offsetMinutes', 'intervalSec', 'keepRecentThreads', 'graceMinutes', 'every'].includes(key) ? undefined : value))
    const receipt = await schedule.command('save', draft)
    if (receipt) emit('saved', receipt.itemId)
  } catch (cause) {
    error.value = String(cause)
  }
}
</script>

<template>
  <form class="card" @submit.prevent="save">
    <div class="row">
      <h2>{{ item.id ? tr('编辑事项') : tr('新建事项') }}</h2>
      <button type="button" @click="emit('close')">{{ tr('取消') }}</button>
    </div>
    <label>{{ tr('事项') }}<input v-model.trim="item.title" required maxlength="240" :placeholder="tr('例如，明天下午三点提醒我参加组会')" /></label>
    <p v-if="automatic" aria-live="polite">
      {{ tr('保存时采用 {0}', [(automatic.slot.start || automatic.slot.due || '').replace('T', ' ')]) }}
      <button type="button" @click="ignoredTitle = item.title">{{ tr('保留原文') }}</button>
    </p>
    <button v-else-if="parsed && ignoredTitle !== item.title" class="parse-time" type="button" @click="useParsed">
      {{ tr('采用识别时间 {0}', [(parsed.slot.start || parsed.slot.due || '').replace('T', ' ')]) }}
    </button>
    <div v-if="!advanced" class="grid">
      <label>{{ item.schedule.slot.due ? tr('截止') : tr('日期') }}
        <input type="date" :value="when.slice(0, 10)" @input="changeDate" />
      </label>
      <label>{{ tr('时间') }}
        <input type="time" :disabled="!when" :value="when.slice(11)" @input="changeTime" />
      </label>
    </div>
    <button v-if="!advanced" type="button" @click="showAdvanced">{{ tr('高级设置') }}</button>
    <template v-else>
      <div class="grid">
        <label>{{ tr('负责人') }}
          <select v-model="item.owner">
            <option value="me">{{ tr('我') }}</option>
            <option value="assistant">{{ tr('小明') }}</option>
            <option value="shared">{{ tr('共同完成') }}</option>
          </select>
        </label>
        <label v-if="schedule.items.some(candidate => candidate.id !== item.id)">{{ tr('父事项') }}
          <select v-model="item.parentId">
            <option :value="undefined">{{ tr('无') }}</option>
            <option v-for="other in schedule.items.filter(candidate => candidate.id !== item.id)" :key="other.id" :value="other.id">{{ other.title }}</option>
          </select>
        </label>
      </div>
      <label>{{ tr('说明与完成条件') }}<textarea v-model="item.description" rows="2" /></label>
      <h3>{{ tr('时间安排（可留空）') }}</h3>
      <SlotFields v-model="item.schedule.slot" />
      <div class="grid">
        <label>{{ tr('重复') }}
          <select v-model="item.schedule.repeat">
            <option value="">{{ tr('不重复') }}</option>
            <option value="daily">{{ tr('按天') }}</option>
            <option value="weekly">{{ tr('按周') }}</option>
            <option value="monthly">{{ tr('按月') }}</option>
            <option value="after">{{ tr('完成后再过几天') }}</option>
          </select>
        </label>
        <label v-if="item.schedule.repeat">{{ tr('间隔') }}<input v-model.number="item.schedule.every" type="number" required min="1" max="365" /></label>
        <label>{{ tr('时区') }}<input v-model.trim="item.schedule.timezone" required /></label>
      </div>
      <p v-if="item.schedule.repeat">{{ tr('夏令时跳过不存在的时刻，重复时刻只取第一次。') }}</p>
      <div v-for="(action, index) in item.actions" :key="action.id || index" class="action-edit content">
        <div class="row">
          <h3>{{ tr('动作 {0}', [index + 1]) }}</h3>
          <label class="check"><input v-model="action.enabled" type="checkbox" />{{ tr('启用') }}</label>
          <button type="button" @click="item.actions.splice(index, 1)">{{ tr('移除') }}</button>
        </div>
        <JobEditor v-model="item.actions[index]" :slot="item.schedule.slot" :timezone="item.schedule.timezone" />
      </div>
      <datalist id="offsets">
        <option value="-1440">{{ tr('提前一天') }}</option>
        <option value="-30">{{ tr('提前半小时') }}</option>
        <option value="0">{{ tr('准时') }}</option>
      </datalist>
      <datalist id="cron-examples">
        <option value="0 9 * * *">{{ tr('每天 9 点') }}</option>
        <option value="0 9,17 * * *">{{ tr('每天 9 点和 17 点') }}</option>
        <option value="0 18 * * 1-5">{{ tr('工作日 18 点') }}</option>
        <option value="0 8 * * 1">{{ tr('周一 8 点') }}</option>
      </datalist>
      <div class="row">
        <select v-model="addKind" :aria-label="tr('动作类型')">
          <option value="reminder">{{ tr('提醒我') }}</option>
          <option value="agent_turn">{{ tr('智能体') }}</option>
          <option value="command">{{ tr('命令或快照') }}</option>
        </select>
        <button type="button" class="add-action" @click="addAction">{{ tr('添加动作') }}</button>
      </div>
    </template>
    <p v-if="error" role="alert" class="danger">{{ error }}</p>
    <button class="primary" :disabled="schedule.busy">{{ tr('保存事项') }}</button>
  </form>
</template>

<style scoped>
.action-edit { border-top: 1px solid var(--glass-border); padding-top: 12px; }
.row select { flex: 1; }
</style>
