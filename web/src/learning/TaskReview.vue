<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { X } from 'lucide-vue-next'
import { t } from '@/i18n'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import { dispatchCommand } from '@/kernel/protocol'
import { extractErrorMessage } from '@/utils/errorMessage'
import { discard, episodeStep, resultLabel, translateMapped, type TaskSession } from './episode'

const props = defineProps<{ session: TaskSession; path?: string; version?: string; line?: number; saving?: boolean }>()
const studio = useStudioStore()
const stage = useStageStore()
const e = computed(() => props.session.episode)
const open = ref(false)
const busy = ref(false)
const error = ref('')
const topic = ref(e.value.topic || '')
const report = ref('unknown')
const includeHypothesis = ref(false)
const axisMode = ref(false)
const line = ref(props.line || 1)
const names = ref('')
const order = computed(() => names.value.trim().split(/[，、,\s]+/).filter(Boolean))
const axis = ref('')
const size = ref<number>()
const hasHelp = computed(() => e.value.actions?.includes('solve'))
const heading = computed(() => {
  if (e.value.first) return translateMapped(resultLabel, e.value.first.result)
  if (e.value.target) return t('等待首次保存 · {0}', [e.value.target.path])
  return e.value.topic || t('回到任务')
})

watch(
  () => props.session.episode.id,
  () => {
    open.value = Boolean(e.value.first)
    error.value = ''
    topic.value = e.value.topic || ''
    report.value = 'unknown'
    includeHypothesis.value = false
    axisMode.value = false
    line.value = props.line || 1
    names.value = ''
    axis.value = ''
    size.value = undefined
  },
)
watch(() => props.path, () => { line.value = props.line || 1 })
watch(() => e.value.first, first => { if (first) open.value = true })

function end() {
  discard(props.session)
  stage.taskSession = null
}

async function act(action: 'bind' | 'save') {
  if (busy.value || props.saving) return
  busy.value = true
  error.value = ''
  const { workspaceId, episode } = props.session
  const current = () => stage.taskSession?.episode.id === episode.id && studio.activeWorkspaceId === workspaceId
  try {
    if (action === 'bind') {
      const session = await episodeStep(workspaceId, 'bind', episode, {
        target: { path: props.path, version: props.version, line: axisMode.value ? line.value : undefined },
        rule: axisMode.value ? { order: order.value, axis: axis.value, size: size.value } : undefined,
      })
      if (current()) {
        stage.taskSession = session
        open.value = false
      }
    } else {
      await dispatchCommand('learn.episode', { workspaceId, action, id: episode.id, revision: episode.revision,
        ...(includeHypothesis.value ? { includeHypothesis: true } : {}),
        topic: topic.value.trim(), report: hasHelp.value ? 'help' : report.value })
      if (current()) stage.taskSession = null
    }
  } catch (cause) {
    error.value = extractErrorMessage(cause, t('操作失败'))
  } finally { busy.value = false }
}
</script>

<template>
  <section class="task-review">
    <div class="task-row">
      <button class="summary" :aria-expanded="open" @click="open = !open">
        <span>{{ heading }}</span><strong>{{ open ? t('收起') : t('核对这一步') }}</strong>
      </button>
      <button :aria-label="t('结束且不保存')" :title="t('结束且不保存')" :disabled="busy" @click="end"><X :size="15" /></button>
    </div>
    <fieldset v-if="open" :disabled="busy || saving">
      <template v-if="!e.target">
        <p>{{ t(session.decision.reason) }}</p>
        <template v-if="version && path">
          <label class="check"><input type="checkbox" v-model="axisMode" />{{ t('按轴序核对数组或元组') }}</label>
          <template v-if="axisMode">
            <label>{{ t('行号') }}<input type="number" min="1" v-model.number="line" /></label>
            <label>{{ t('从左到右的轴名') }}<input v-model="names" :placeholder="t('例如 通道,设备,次数')" /></label>
            <label>{{ t('要改的轴') }}<select v-model="axis"><option disabled value="">{{ t('选择轴名') }}</option>
              <option v-for="(name, i) in order" :key="i" :value="name">{{ name }}</option>
            </select></label>
            <label>{{ t('新的大小') }}<input type="number" min="1" v-model.number="size" /></label>
            <p>{{ t('只改这一行中的一组整数，例如 [4, 4, 5]。其他改动无法核对。') }}</p>
          </template>
          <p v-else>{{ t('只记录首次保存，不判断改动是否正确。') }}</p>
          <button class="primary" :disabled="axisMode && (!order.includes(axis) || !size || !line)" @click="act('bind')">{{ t('核对这个文件的下一次保存') }}</button>
        </template>
        <p v-else>{{ t('需要核对修改时，请先打开可编辑的文本文件。') }}</p>
      </template>
      <p v-if="e.rule">{{ t('第 {0} 行 · {1} · 将 {2} 改为 {3}', [e.target?.line, e.rule.order.join(' / '), e.rule.axis, e.rule.size]) }}</p>
      <p v-if="e.first?.uncertain">{{ t('期间有其他操作或版本变化，独立性待确认。') }}</p>
      <p v-if="hasHelp">{{ t('已请求直接给结论，本次按得到帮助记录。') }}</p>
      <template v-if="!e.target || e.first">
        <template v-if="e.hypothesis">
          <p>{{ t('待核对的推测') }} · {{ e.hypothesis.statement }}</p>
          <p>{{ e.hypothesis.probe }} {{ e.hypothesis.related }}</p>
          <label class="check"><input type="checkbox" v-model="includeHypothesis" />{{ t('一并保存推测和验证问题') }}</label>
        </template>
        <label>{{ t('下次接着学的主题') }}<input v-model="topic" maxlength="60" :readonly="!!e.previous" /></label>
        <label v-if="!hasHelp">{{ t('关键一步') }}
          <select v-model="report">
            <option value="unknown">{{ t('不确定') }}</option>
            <option v-if="e.first && !e.first.uncertain && e.first.result !== 'unknown'" value="self">{{ t('自己完成，没看过提示或答案') }}</option>
            <option value="help">{{ t('有提示或由别人完成') }}</option>
          </select>
        </label>
        <p>{{ t('仅本人在此工作区使用。保存主题、来源位置、教学选择和核对结果，不保存文件内容。') }}</p>
        <button :disabled="!topic.trim()" class="primary" @click="act('save')">{{ t('保存到学习记录') }}</button>
      </template>
      <button @click="end">{{ t('结束且不保存') }}</button>
      <p v-if="error" role="alert">{{ error }}</p>
    </fieldset>
  </section>
</template>

<style scoped>
.task-review {
  position: relative; flex: none; max-height: 46%; overflow: auto; overscroll-behavior: contain;
  background: var(--bg-elevated); border-bottom: 1px solid var(--glass-popover-frosted-border);
  color: var(--ink-secondary); font-size: 13px; padding: 0 12px;
}
.task-row, .summary, .check { display: flex; align-items: center; gap: 8px; }
.summary { flex: 1; min-width: 0; justify-content: space-between; }
.summary span { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.summary strong { flex: none; color: var(--accent-color); }
fieldset { border: 0; padding: 4px 0 12px; margin: 0 auto; display: grid; gap: 8px; min-width: 0; max-width: 520px; }
label:not(.check) { display: grid; grid-template-columns: minmax(75px, 35%) minmax(0, 1fr); gap: 8px; align-items: center; }
p { margin: 0; line-height: 1.6; overflow-wrap: anywhere; }
input:not([type=checkbox]), select, fieldset button { background: var(--bg-subtle); color: var(--ink-primary); padding: 6px 10px; border-radius: 10px; min-width: 0; }
button, input:not([type=checkbox]), select { min-height: 36px; font: inherit; }
button.primary { color: var(--accent-color); font-weight: 600; }
button:disabled { opacity: .5; }
@media (pointer: coarse) { button, input:not([type=checkbox]), select { min-height: 44px; } }
</style>
