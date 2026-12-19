<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { dispatchCommand } from '@/kernel/protocol'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { t } from '@/i18n'
import TaskMetrics from './TaskMetrics.vue'
import { attributionLabel, discard, episodeStep, resultLabel, returnToTask, type Episode } from './episode'

const props = defineProps<{ workspaceId: string; canAsk?: boolean; agendaId?: string; sourceId?: string }>()
const emit = defineEmits<{ close: []; discuss: [text: string]; graph: [episode: Episode] }>()
const stage = useStageStore()
const studio = useStudioStore()
const history = ref<Episode[]>([])
const methods: Record<string, string> = { explain: '白板讲解', solve: '直接说结论', guide: '让我推一步', probe: '换条件试试', clarify: '核对前提', explore: '比较两种解释' }
type Comparison = { method: string; trials: number; independent: number }
const compared = ref('')
const counts = ref<Comparison[]>([])
async function compare(id: string) {
  if (compared.value === id) { compared.value = ''; return }
  busy.value = true
  try {
    const res = await dispatchCommand<{ seq: number; comparisons: Comparison[] | null }>('learn.episode', {
      action: 'compare', workspaceId: props.workspaceId, id,
    })
    if (res.seq < latest) return
    counts.value = res.comparisons || []
    compared.value = id
  } catch (cause) { error.value = String(cause) }
  finally { busy.value = false }
}
const before = ref<number>()
const busy = ref(false)
const opened = ref(!!props.agendaId)
const error = ref('')
let disposed = false
const cursor = ref(0)
let latest = 0
onBeforeUnmount(() => { disposed = true })

if (props.agendaId) void load()
watch(() => studio.projected.recentEvents.find(ev => ev.kind === 'learn.episode.changed' && ev.workspaceId === props.workspaceId)?.seq, seq => {
  if (!seq || seq <= cursor.value) return
  latest = Math.max(latest, seq)
  compared.value = ''
  history.value = []
  if (opened.value && !busy.value) void load()
})

async function load(older = false) {
  if (busy.value || disposed) return
  busy.value = true
  error.value = ''
  try {
    const res = await dispatchCommand<{ history: Episode[]; seq: number; before?: number }>('learn.episode', {
      workspaceId: props.workspaceId, action: props.agendaId ? 'review' : 'history', before: older ? before.value : undefined,
      agendaId: props.agendaId, sourceId: props.sourceId,
    })
    if (res.seq < latest) throw new Error(t('学习资料已变化，请重新核对。'))
    cursor.value = res.seq
    history.value = [...(older ? history.value : []), ...res.history]
    before.value = res.before
  } catch (cause) { error.value = String(cause) }
  finally { busy.value = false }
}

async function act(e: Episode, action: 'withdraw' | 'correct' | 'start' | 'back') {
  if (busy.value || disposed || props.workspaceId !== studio.activeWorkspaceId) return
  busy.value = true
  error.value = ''
  const workspaceId = props.workspaceId
  try {
    if (action === 'back') {
      emit('close')
      await returnToTask(studio, stage, workspaceId, e.origin)
      return
    }
    if (action === 'start') {
      const origin = { threadId: studio.activeThreadId || undefined, path: stage.activeSpoke === 'canvas' ? studio.activeFilePath || undefined : undefined }
      const session = await episodeStep(workspaceId, 'start', undefined, { previous: e.id, origin, agendaId: props.agendaId, sourceId: props.sourceId })
      if (disposed || workspaceId !== studio.activeWorkspaceId || stage.taskSession) return discard(session)
      stage.taskSession = session
      emit('close')
      if (stage.activeSpoke !== 'canvas') stage.closeSpoke()
      return
    }
    await dispatchCommand('learn.episode', { action, workspaceId, id: e.id })
    history.value = []
  } catch (cause) { error.value = String(cause); return }
  finally { busy.value = false }
  await load()
}

function schedule(e: Episode) {
  stage.openSchedule({ text: t('留五分钟练习'), reviewAt: e.reviewAt,
    source: { kind: 'learn', ref: 'episode/v1/' + e.id, workspaceId: props.workspaceId } }, studio.isMobile)
  emit('close')
}

function toggle(event: Event) {
  opened.value = (event.target as HTMLDetailsElement).open
  if (opened.value && !props.agendaId) void load()
}
</script>

<template>
  <details :open="opened" @toggle="toggle">
    <summary>{{ t('真实任务记录') }}</summary>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-else-if="busy">{{ t('正在处理…') }}</p>
    <p v-else-if="!history.length">{{ t('从划选内容进入白板，回到原任务后可保存这次经历。') }}</p>
    <TaskMetrics v-if="opened && !agendaId && history.length" :key="workspaceId" :workspace-id="workspaceId" :since="cursor" />
    <fieldset v-for="e in history" :key="e.id" :disabled="busy">
      <strong>{{ e.topic }} · {{ new Date(e.created).toLocaleDateString() }}</strong>
      <span v-if="e.origin.path">{{ e.origin.path }}{{ e.origin.line ? ' · ' + e.origin.line : '' }}</span>
      <span v-if="e.first">{{ e.target?.path }} · {{ t(resultLabel[e.first.result]) }}</span>
      <span v-if="e.rule">{{ t('第 {0} 行 · {1} · 将 {2} 改为 {3}', [e.target?.line, e.rule.order.join(' / '), e.rule.axis, e.rule.size]) }}</span>
      <span>{{ t(attributionLabel[e.attribution]) }}{{ e.delayedChange ? ' · ' + t('间隔一天以上，换轴或换序后首次改对') : '' }}</span>
      <template v-if="e.hypothesis">
        <span>{{ t('待核对的推测') }} · {{ e.hypothesis.statement }}</span>
        <span>{{ e.hypothesis.probe }}</span>
        <div>
          <button v-if="canAsk" @click="emit('discuss', e.hypothesis.probe)">{{ t('预览给 Agent 的问题') }}</button>
          <button v-if="!agendaId" @click="emit('graph', e)">{{ t('加入知识图谱') }}</button>
        </div>
      </template>
      <span>{{ t(e.next.reason) }}</span>
      <button v-if="e.rule" @click="compare(e.id)">{{ t('查看隔日表现') }}</button>
      <template v-if="compared === e.id">
        <small v-if="!counts.length">{{ t('暂无可比较的记录') }}</small>
        <small v-for="c in counts" :key="c.method">{{ t(methods[c.method]) }} · {{ t('首次改对 {0}/{1} 次', [c.independent, c.trials]) }}</small>
        <small>{{ t('只看本主题换轴或换序后 1 至 30 天内的独立尝试，不能据此确定教法效果。') }}</small>
      </template>
      <div>
        <button v-if="!agendaId" @click="schedule(e)">{{ t('安排复习') }}</button>
        <button v-if="!stage.taskSession && (studio.activeThreadId || studio.activeFilePath)" @click="act(e, 'start')">{{ t('在当前任务再试') }}</button>
        <button @click="act(e, 'back')">{{ t('回到原任务') }}</button>
        <button v-if="e.attribution !== 'assisted'" @click="act(e, 'correct')">{{ t('那次有人帮我') }}</button>
        <button @click="act(e, 'withdraw')">{{ t('撤回这次记录') }}</button>
      </div>
    </fieldset>
    <button v-if="before" :disabled="busy" @click="load(true)">{{ t('更早的记录') }}</button>
  </details>
</template>

<style scoped>
summary { cursor: pointer; line-height: 2.8; color: var(--ink-primary); }
fieldset { border: 0; border-top: 1px solid var(--glass-popover-frosted-border); padding: 12px 0; margin: 0; min-width: 0; display: grid; gap: 4px; }
div { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 6px; }
button { background: var(--bg-subtle); color: var(--ink-primary); font-size: 13px; border-radius: 10px; padding: 6px 10px; min-height: 40px; }
</style>
