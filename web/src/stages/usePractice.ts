import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { dispatchCommand } from '@/kernel/protocol'
import { makeClientId } from '@/stores/threadModule'
import { useStudioStore } from '@/stores/studio'
import { type PracticeSeed, useStageStore } from '@/stores/stageStore'
import { buildFollowUpWhiteboardPrompt } from '@/kernel/whiteboardSpec'
import { t } from '@/i18n'

type Method = 'hint' | 'example' | 'feedback'
export interface Practice {
  coaching?: { method: Method; reason: string; comparisons: { method: Method; trials: number; independent: number; steps: number }[] }
  task: { id: string; topic: string; title: string; context: string; question: string; options?: string[]; format: string; reason: string }
  steps: { id: string; kind: string; text: string; result: string; answer?: string; assisted?: boolean; at: string }[]
  judgement: string
  hints: number
  revealed: boolean
  repeat: boolean
  saved: boolean
  next: { topic?: string; reason: string; reviewAt?: string }
}

interface Reply {
  seq?: number
  practice?: Practice
  history?: Practice[]
  before?: number
  stop?: string
}

export function usePractice(seed: PracticeSeed, close: () => void) {
  const studio = useStudioStore()
  const stage = useStageStore()
  const workspaceId = seed.workspaceId
  const thread = computed(() => studio.projected.threads.find(v => v.id === seed.threadId && v.workspaceId === workspaceId && v.kind === 'direct'))
  const agentId = thread.value?.agentId
  const recipient = computed(() => thread.value?.agentId === agentId && agentId ? studio.agentById.get(agentId) : undefined)
  const current = ref<Practice>()
  const history = ref<Practice[]>([])
  const before = ref<number>()
  const answer = ref('')
  const assisted = ref(false)
  const busy = ref(false)
  const error = ref('')
  const stop = ref('')
  const preview = ref<string>()
  const draw = ref(false)
  const last = computed(() => current.value?.steps.at(-1))
  const submitted = computed(() => current.value?.steps.some(s => s.kind === 'submit'))
  let disposed = false
  let refresh = 0
  let knownSeq = 0
  let changedAt = 0
  let pending: { key: string; operation: string } | undefined
  let message: { content: string; clientId: string } | undefined
  const temporary = new Set<string>()

  function discardTemporary() {
    if (!temporary.size) return
    const ids = [...temporary]
    temporary.clear()
    void dispatchCommand('learn.practice', { workspaceId, action: 'discard', ids, operation: makeClientId() }).catch(() => {})
  }

  function command(action: string, data: Record<string, unknown> = {}) {
    const key = JSON.stringify([action, data])
    if (pending?.key !== key) pending = { key, operation: makeClientId() }
    return dispatchCommand<Reply>('learn.practice', { workspaceId, action, operation: pending.operation, ...data })
      .then(result => { pending = undefined; return result })
  }

  async function run(fn: () => Promise<void>) {
    if (busy.value || disposed) return
    busy.value = true
    error.value = ''
    try { await fn() }
    catch (cause) { error.value = cause instanceof Error ? cause.message : String(cause) }
    finally { busy.value = false }
  }

  async function refreshHistory(older = false) {
    const version = ++refresh
    const result = await dispatchCommand<Reply>('learn.practice', { workspaceId, action: 'history', before: older ? before.value : undefined })
    if (disposed || version !== refresh || (result.seq ?? 0) < knownSeq) return
    knownSeq = result.seq ?? knownSeq
    history.value = [...(older ? history.value : []), ...(result.history || [])]
    before.value = result.before
    if (current.value?.saved) {
      current.value = history.value.find(v => v.task.id === current.value?.task.id)
      if (!current.value) stop.value = t('学习记录已变化，请重新查看。')
    }
  }

  function show(view?: Practice) {
    current.value = view
    assisted.value = false
    preview.value = undefined
    answer.value = error.value = stop.value = ''
    draw.value = false
    message = undefined
  }
  function start(topic = '', id = '', agendaId = '') {
    return run(async () => {
      const result = await command('start', { topic, id, agendaId })
      // The scheduled instance can be reopened from another device. All
      // other examples belong to this dialog, including earlier variants.
      if (result.practice && !agendaId) {
        if (temporary.size >= 32) discardTemporary()
        temporary.add(result.practice.task.id)
        if (disposed) discardTemporary()
      }
      if (disposed) return
      show(result.practice)
      stop.value = result.stop || ''
    })
  }
  async function step(action: string) {
    const data = await command(action, { id: current.value?.task.id, ...(action === 'submit' ? { value: answer.value, external: assisted.value } : {}) })
    if (data.practice?.coaching && changedAt > (data.seq ?? 0)) data.practice.coaching = undefined
    current.value = data.practice
    if (action === 'submit' && last.value?.result !== 'conflict') answer.value = ''
  }
  function change(action: 'save' | 'correct' | 'withdraw') {
    return run(async () => {
      const view = current.value
      if (!view) return
      const ack = await command(action, { id: view.task.id, lastStep: last.value?.id })
      temporary.delete(view.task.id)
      if (disposed) return
      knownSeq = Math.max(knownSeq, ack.seq ?? 0)
      if (action === 'withdraw') show()
      else view.saved = true
      history.value = []
      await refreshHistory()
    })
  }
  function ask() {
    const view = current.value
    if (!view) {
      preview.value = (seed.topic ? '围绕「' + seed.topic + '」，' : '') + '请只用我在当前对话里提供的材料出一道题。如果材料不足，先问我想练什么。一次只问一个问题，等我回答后再核对思路。'
      return
    }
    const submitted = view.steps.filter(s => s.answer).at(-1)
    preview.value = [view.task.context, view.task.question, ...(view.task.options || []),
      submitted ? '我填了 ' + submitted.answer + '。' : '', '请解释这里的关键一步。'].filter(Boolean).join('\n')
  }
  function send() {
    return run(async () => {
      if (!recipient.value || !preview.value?.trim()) return
      const question = preview.value.trim()
      const content = draw.value ? buildFollowUpWhiteboardPrompt({ question, continuity: [] }) : question
      if (message?.content !== content) message = { content, clientId: makeClientId() }
      if (current.value && !current.value.saved && last.value?.kind !== 'ask') await step('ask')
      if (disposed || !recipient.value || !thread.value || !preview.value || preview.value.trim() !== question) return
      await dispatchCommand('thread.send', {
        ...message, threadId: thread.value.id, practiceWorkspace: workspaceId, practiceAgent: agentId, interrupt: false,
      })
      if (!disposed) {
        if (stage.activeSpoke === 'canvas' && !stage.companionOpen) stage.toggleCompanion()
        close()
      }
    })
  }
  function schedule() {
    if (!current.value?.saved) return
    stage.openSchedule({
      text: t('留五分钟练习'), reviewAt: current.value.next.reviewAt,
      source: { kind: 'learn', ref: 'goal/v1/' + current.value.task.id, workspaceId },
    }, studio.isMobile)
    close()
  }
  watch(() => studio.projected.recentEvents.find(e => e.kind === 'learn.practice.changed' && e.workspaceId === workspaceId)?.seq, seq => {
    if (!seq || seq <= knownSeq) return
    changedAt = Math.max(changedAt, seq)
    if (current.value?.coaching) current.value.coaching = undefined
    if (seed.reflection && !current.value) return
    history.value = []
    if (seed.agendaId && !busy.value) { close(); return }
    void refreshHistory().catch(err => { if (current.value?.saved) show(); error.value = String(err) })
  })
  watch([() => studio.activeWorkspaceId, () => studio.activeThreadId, () => studio.sessionEpoch], close)
  onMounted(() => {
    if (seed.reflection) return
    if (seed.agendaId) void start('', seed.recordId, seed.agendaId)
    else void run(() => refreshHistory())
  })
  onBeforeUnmount(() => {
    disposed = true
    discardTemporary()
  })
  return { current, history, before, answer, assisted, busy, error, stop, preview, draw, last, submitted, recipient, show, start, change, ask, send, schedule,
    act: (action: string) => run(() => step(action)), more: () => run(() => refreshHistory(true)) }
}
