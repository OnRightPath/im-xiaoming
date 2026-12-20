<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  ArrowLeft, ArrowRight, BookOpen, CalendarPlus, CheckCircle2, ChevronRight,
  Lightbulb, Network, RefreshCw, Sparkles, X,
} from 'lucide-vue-next'
import { renderMathText, renderTexBlock } from '@/kernel/markdown'
import { useScratchStore } from '@/stores/scratchStore'
import { useModalDialog } from '@/utils/useModalDialog'
import { useStageStore, type PracticeSeed } from '@/stores/stageStore'
import { t } from '@/i18n'
import type { Episode } from '@/learning/episode'
import TaskHistory from '@/learning/TaskHistory.vue'
import KnowledgePanel from './KnowledgePanel.vue'
import { usePractice } from './usePractice'

const props = defineProps<{ seed: PracticeSeed }>()
const emit = defineEmits<{ close: [] }>()
const close = () => emit('close')
const dialog = ref<HTMLElement | null>(null)
const body = ref<HTMLElement | null>(null)
const feedback = ref<HTMLElement | null>(null)
useModalDialog({ containerRef: dialog, onDismiss: close })
const { current, history, before, answer, assisted, busy, error, stop, preview, draw, last, submitted,
  recipient, show, start, change, ask, send, schedule, act, more, board, openBoard, explain, endPreview } = usePractice(props.seed, close)
const stage = useStageStore()
const network = ref(!!(props.seed.graphDraft || props.seed.diagram || props.seed.graphView))
const view = ref(props.seed.graphView)
const graphVisible = computed(() => network.value && !current.value && preview.value === undefined)
const practiceRef = ref<string>()
function collectPractice() {
  const v = current.value
  if (!v?.saved) return
  practiceRef.value = v.task.id
  graphFocus('base:' + v.task.topic, false)
  show()
  network.value = true
}
const lesson = computed(() => {
  const plan = board.value?.lesson
  return plan?.version === 'lesson-v1' && plan.action !== 'example' ? plan : undefined
})
function useSuggestion() {
  if (!lesson.value || !preview.value || !board.value) return
  preview.value = preview.value.includes(board.value.instruction)
    ? preview.value.replace(board.value.instruction, lesson.value.instruction)
    : preview.value + '\n' + lesson.value.instruction
}
function launchBoard() {
  return send(!detached && stage.activeSpoke !== 'whiteboard')
}
function graphFocus(id: string, domain: boolean) {
  focus.value = id
  view.value = domain ? 'domain' : 'personal'
}
const retrying = ref(false)
const matched = computed(() => last.value?.kind === 'submit' && last.value.result !== 'conflict')
const title = computed(() => {
  if (preview.value !== undefined) return board.value ? t('白板讲解') : t('带回对话')
  if (current.value) return current.value.task.title
  if (network.value) return t('知识图谱')
  return props.seed.reflection ? t('我来试') : t('学习练习')
})
watch([() => current.value?.task.id, network, () => preview.value !== undefined], () => {
  if (body.value) body.value.scrollTop = 0
}, { flush: 'post' })
watch(() => last.value?.id, () => {
  retrying.value = false
  if (!feedback.value || current.value?.saved || preview.value !== undefined) return
  if (body.value) body.value.scrollTop = 0
  feedback.value.scrollIntoView?.({ block: 'nearest' })
}, { flush: 'post' })

const labels: Record<string, string> = {
  unaided: '本次首次作答正确，未记录到帮助', assisted: '看过提示、同题或得到帮助', conflict: '首次作答与题目条件不符',
  recognition: '从选项中辨认正确', demonstration: '固定示例正确，独立表现仍待确认', ambiguous: '结果吻合，思路仍无法区分', unknown: '尚未提交',
}
const scratch = useScratchStore()
const thought = ref('')
const focus = ref('')
const candidate = ref<PracticeSeed>()
function reviewCandidate(e: Episode) {
  if (!e.hypothesis) return
  candidate.value = { ...props.seed, topic: e.topic, graphDraft: {
    statement: e.hypothesis.statement + '\n' + e.hypothesis.probe, related: e.hypothesis.related,
    source: t('待核对的推测') + ' · ' + e.hypothesis.reply,
  } }
  focus.value = ''
  view.value = 'personal'
  network.value = true
}
const methods = { feedback: '只看反馈', hint: '看提示', example: '看例子' }
function back() {
  if (preview.value !== undefined) {
    endPreview()
  }
  else if (current.value) show()
  else if (props.seed.graphDraft || props.seed.diagram) close()
  else {
    network.value = false
    practiceRef.value = undefined
    if (candidate.value) { focus.value = ''; view.value = 'personal' }
    candidate.value = undefined
  }
}
const savedThought = ref('')
const comparing = ref(false)
async function saveThought() {
  if (!thought.value.trim() || busy.value) return
  busy.value = true
  const content = thought.value
  try {
    const note = await scratch.addScratch({ content, title: props.seed.topic, workspaceId: props.seed.workspaceId,
      sourceKind: 'whiteboard', sourceRef: props.seed.reflection?.source })
    if (note) savedThought.value = content
  } catch (cause) { error.value = String(cause) }
  finally { busy.value = false }
}
function discuss() {
  const entry = props.seed.reflection
  if (!entry) return
  preview.value = [props.seed.topic, entry.tex, entry.context, entry.code, entry.question, t('原讲解'), entry.reference, t('我的想法'), thought.value,
    t('请先核对原讲解的前提，再指出我的思路里第一处需要核对的地方。')].filter(Boolean).join('\n')
}
const detached = new URLSearchParams(location.search).get('view') === 'whiteboard'
</script>

<template>
  <div :class="{ closedBook: seed.reflection }" class="practice-shade" @mousedown.self="close">
    <section ref="dialog" role="dialog" aria-modal="true" :aria-label="title" tabindex="-1" class="practice" :class="{ expanded: graphVisible }">
      <header>
        <button v-if="network || current && !seed.agendaId || preview !== undefined" :disabled="busy" :aria-label="t('返回')" @click="back"><ArrowLeft /></button>
        <BookOpen v-else class="book" />
        <div class="heading">
          <strong>{{ title }}</strong>
          <small v-if="current && preview === undefined">{{ current.saved ? t('已保存 · 仅此工作区') : t('临时练习 · 默认不保存') }}</small>
        </div>
        <button v-if="graphVisible && seed.graphView && !seed.diagram" :disabled="busy" @click="back"><BookOpen />{{ t('学习练习') }}</button>
        <button :aria-label="t('关闭')" @click="close"><X /></button>
      </header>
      <div ref="body" class="body">
        <fieldset :key="current?.task.id" :disabled="busy" :aria-busy="busy">
          <template v-if="preview !== undefined">
            <p>{{ board ? t('核对要交给白板讲解的内容。') : t('下方内容将进入普通对话，可以先修改。') }}</p>
            <aside v-if="lesson" class="lesson">
              <strong>{{ t('建议讲法') }}</strong>
              <p>{{ lesson.instruction }}</p>
              <details>
                <summary>{{ t('为什么这样教') }}</summary>
                <p>{{ lesson.reason }}</p>
                <div v-for="step in lesson.steps" :key="step.topic">
                  <strong>{{ step.title }}</strong>
                  <small v-if="!step.basis?.length"> · {{ step.state === 'disputed' ? t('材料待核对') : t('暂无可用记录') }}</small>
                  <p v-for="b in step.basis" :key="b.task">
                    {{ b.current ? t('本题') : new Date(b.at).toLocaleString() }} · {{ b.result === 'mixed' ? t('多次作答有分歧') : t(labels[b.result]) }}
                    {{ b.assisted && b.result !== 'assisted' ? t('得到帮助后') : '' }}
                  </p>
                </div>
              </details>
              <button type="button" class="next" :disabled="!preview.trim() || preview.includes(lesson.instruction)" @click="useSuggestion">
                {{ preview.includes(lesson.instruction) ? t('已加入问题') : t('把建议加入问题') }}
              </button>
            </aside>
            <textarea v-model="preview" :aria-label="t('问题')" rows="6" />
            <label v-if="!board"><input type="checkbox" v-model="draw" />{{ t('请画图讲解') }}</label>
            <button class="primary" :disabled="!recipient || !preview.trim()" @click="board ? launchBoard() : send()">{{ t('发送给 {0}', [recipient?.name || '—']) }}</button>
          </template>
          <KnowledgePanel v-else-if="network && !current" :seed="candidate || seed" :draft="thought" :can-ask="!!recipient" :initial="focus" :view="view" :labels="labels"
            :practice-ref="practiceRef" @reviewed="practiceRef = undefined"
            @focus="graphFocus" @board="openBoard" @practice="start($event)" @ask="preview = $event" />
          <template v-else-if="seed.reflection && !current">
            <p class="meta">{{ seed.topic }}</p>
            <div v-if="seed.reflection.tex" class="formula" v-html="renderTexBlock(seed.reflection.tex, true)" />
            <p v-if="seed.reflection.context" class="conditions math-text" v-html="renderMathText(seed.reflection.context)" />
            <pre v-if="seed.reflection.code" class="conditions mono">{{ seed.reflection.code }}</pre>
            <h2 class="math-text" v-html="renderMathText(seed.reflection.question)" />
            <textarea v-model="thought" :aria-label="t('我的想法')" :placeholder="t('先写下想法，只有你能看到。')" rows="4" />
            <div v-if="comparing" class="feedback">
              <strong>{{ t('原讲解') }}</strong>
              <span class="conditions math-text" v-html="renderMathText(seed.reflection.reference)" />
            </div>
            <div class="actions">
              <button class="primary" @click="comparing = !comparing">{{ comparing ? t('收起原讲解') : t('对照原讲解') }}</button>
              <button @click="network = true">{{ t('加入知识图谱') }}</button>
              <button v-if="recipient" @click="discuss">{{ t('问当前 Agent') }}</button>
              <button :disabled="!thought.trim() || savedThought === thought" @click="saveThought">
                {{ savedThought && savedThought === thought ? t('已存入随记') : t('存入随记') }}
              </button>
            </div>
            <p class="meta">{{ t('这里只作自查。存入随记不会更新学习记录。') }}</p>
          </template>
          <template v-else-if="current">
            <div class="question">
              <p class="context">{{ current.task.context }}</p>
              <h2>{{ current.task.question }}</h2>
            </div>
            <div v-if="last" ref="feedback" role="status" class="feedback"
              :class="{ matched, conflict: last.result === 'conflict' }">
              <strong v-if="last.answer">
                <CheckCircle2 v-if="matched" /><RefreshCw v-else />
                {{ last.result === 'conflict' ? t('再核对一下') : t('结果吻合') }} · {{ last.answer }}
              </strong>
              <strong v-else-if="last.kind === 'hint'"><Lightbulb />{{ t('提示') }}</strong>
              {{ last.text }}
            </div>
            <p v-if="current.repeat && !submitted" class="meta">{{ t('这道题之前出现过，只作练习。') }}</p>
            <form v-if="!current.saved && (!matched || retrying)" @submit.prevent="answer.trim() && act('submit')">
              <div v-if="current.task.options" class="choices">
                <label v-for="(option,i) of current.task.options" :key="option" class="option">
                  <input type="radio" name="choice" v-model="answer" :value="String(i+1)" />{{ option }}
                </label>
              </div>
              <input v-else v-model="answer" :aria-label="t('我的答案')" autocomplete="off"
                :inputmode="current.task.format === 'number' ? 'numeric' : 'text'"
                :placeholder="current.task.format === 'number' ? t('填写一个数') : t('按顺序填写，用逗号分隔')" />
              <label v-if="!last && !current.repeat"><input type="checkbox" v-model="assisted" />{{ t('看过答案或有人帮我') }}</label>
              <button type="submit" class="primary" :disabled="!answer.trim()">{{ t('核对') }}</button>
              <div v-if="!current.revealed" class="actions help">
                <button type="button" v-if="!current.steps.some(s => s.kind === 'example')" :class="{ next: current.coaching?.method === 'example' }" @click="act('example')">{{ t('看例子') }}</button>
                <button type="button" :class="{ next: current.coaching?.method === 'hint' }" v-if="current.hints < 2" @click="act('hint')"><Lightbulb />{{ t('提示') }}</button>
                <button type="button" @click="act('reveal')">{{ t('直接看答案') }}</button>
              </div>
            </form>
            <div class="actions task-actions">
              <button v-if="submitted && current.next.topic" :class="matched && !retrying ? 'primary' : 'next'" @click="start('', current.task.id)">{{ t('接着试') }}<ArrowRight /></button>
              <button v-else-if="submitted" :class="matched && !retrying ? 'primary' : 'next'" @click="close">{{ t('到这里') }}</button>
              <button v-if="matched && !current.saved && !retrying" @click="retrying = true">{{ t('再答一次') }}</button>
              <button @click="start(current.task.topic, current.task.id)">{{ t('换一题') }}</button>
              <button v-if="recipient && submitted" @click="explain">{{ t('白板讲解') }}</button>
              <button v-if="recipient && !current.saved" @click="ask">{{ t('问当前 Agent') }}</button>
            </div>
            <aside v-if="current.coaching">
              <strong>{{ t('建议先{0}', [t(methods[current.coaching.method])]) }}</strong>
              <details>
                <summary>{{ t('查看隔日表现') }}</summary>
                <p>{{ current.coaching.reason }}</p>
                <p v-for="c in current.coaching.comparisons" :key="c.method">
                  {{ t(methods[c.method]) }} · {{ c.trials ? t('首次答对 {0}/{1} 次，额外帮助 {2} 步', [c.independent,c.trials,c.steps]) : t('暂无可比较的记录') }}
                </p>
                <p>{{ t('只比较已保存的同类首次答错记录和 1 至 30 天后的新题。多种帮助混用时不归因。') }}</p>
              </details>
            </aside>
            <details v-if="current.steps.length > 1 || submitted">
              <summary>{{ t(labels[current.judgement]) }}</summary>
              <p v-for="s of current.steps" :key="s.id">{{ s.answer }} {{ s.assisted ? t('得到帮助后') : '' }} {{ s.text }}</p>
            </details>
            <details v-if="current.task.reason || last">
              <summary>{{ t('为什么这样教') }}</summary>
              <p>{{ last ? current.next.reason : current.task.reason }}</p>
            </details>
            <details v-if="submitted && !current.saved">
              <summary>{{ t('下次接着学') }}</summary>
              <p>{{ t('保存这道题的作答、帮助和时间，关联同类记录，供本人在此工作区续学和比较教法。撤回会停止使用，原日志仍保留。') }}</p>
              <button class="primary" @click="change('save')">{{ t('允许使用本次作答') }}</button>
            </details>
            <div v-if="current.saved" class="actions record-actions">
              <button @click="collectPractice"><Network />{{ t('加入知识图谱') }}</button>
              <button v-if="!detached && !seed.agendaId" @click="schedule"><CalendarPlus />{{ t('安排复习') }}</button>
              <button v-if="current.judgement !== 'assisted'" @click="change('correct')">{{ t('那次有人帮我') }}</button>
              <button class="withdraw" @click="change('withdraw')">{{ t('撤回这次记录') }}</button>
            </div>
          </template>
          <template v-else>
            <p v-if="stop" role="status">{{ stop }}</p>
            <template v-if="!seed.agendaId">
              <div v-if="history.length" class="recent">
                <button class="resume" @click="show(history[0])">
                  <small>{{ t('上次练到') }}</small>
                  <strong>{{ history[0].task.title }}<ChevronRight /></strong>
                  <small>{{ t(labels[history[0].judgement]) }}</small>
                </button>
                <button v-if="history[0].next?.topic" class="primary" @click="start('', history[0].task.id)">{{ t('接着试') }}<ArrowRight /></button>
              </div>
              <p v-else-if="!busy && !error && !stop" class="meta">{{ t('还没有保存的练习。') }}</p>
              <div class="actions tools">
                <button v-if="recipient" :class="{ primary: !history.length }" @click="ask">
                  <Sparkles />{{ seed.topic ? t('试试「{0}」', [seed.topic]) : t('用当前对话出题') }}
                </button>
                <button :class="{ primary: !recipient && !history.length }" @click="network = true"><Network />{{ t('我的知识图谱') }}</button>
              </div>
              <div v-if="!detached || history.length || before" class="records">
                <details v-if="history.length || before">
                  <summary>{{ t('查看或撤回学习记录') }}</summary>
                  <button v-for="v of history" :key="v.task.id" class="option" @click="show(v)">
                    <span>{{ v.task.title }}</span><small>{{ new Date(v.steps[0].at).toLocaleString() }}</small>
                  </button>
                  <button v-if="before" @click="more">{{ t('更早的记录') }}</button>
                </details>
                <TaskHistory v-if="!detached" :workspace-id="seed.workspaceId" :can-ask="!!recipient"
                  @close="close" @graph="reviewCandidate" @discuss="preview = $event" />
              </div>
            </template>
          </template>
        </fieldset>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-if="busy" class="meta">{{ t('正在处理…') }}</p>
    </section>
  </div>
</template>

<style scoped>
.practice.expanded { width:min(100%,1440px); height:min(100%,960px); background:var(--bg-surface); }
.expanded .body { display:flex; flex:1; min-height:0; padding:0; overflow:hidden; }
.expanded .body > fieldset { width:100%; min-height:0; grid-template-rows:minmax(0,1fr); }

.practice-shade {
  position: fixed; inset: 0; z-index: 1500; background: var(--bg-scrim); display: grid; grid-template: minmax(0, 1fr) / minmax(0, 1fr); place-items: center;
  padding: max(12px,var(--safe-top,0px)) 12px max(12px,var(--safe-bottom,0px));
}
.practice {
  --inset: clamp(14px, 4vw, 26px);
  --line: color-mix(in srgb, var(--ink-primary) 11%, transparent);
  --tile: color-mix(in srgb, var(--bg-surface) 84%, transparent);
  display: flex; flex-direction: column; width: min(100%, 600px); min-width: 0; max-height: 100%; overflow: hidden;
  border-radius: 24px; border: 1px solid var(--glass-popover-frosted-border);
  background: var(--glass-popover-frosted-bg), var(--bg-elevated);
  box-shadow: var(--glass-popover-frosted-shadow);
  color: var(--ink-primary); font-size: 15px; line-height: 1.6; overflow-wrap: anywhere;
}
@supports (backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px)) {
  .practice {
    background: var(--glass-popover-frosted-bg), color-mix(in srgb, var(--bg-elevated) 74%, transparent);
    backdrop-filter: var(--glass-blur-popover); -webkit-backdrop-filter: var(--glass-blur-popover);
  }
}
.body { overflow: auto; overscroll-behavior: contain; padding: 16px var(--inset); scroll-padding: 16px; }
header, .actions, label, .recent, .feedback strong { display: flex; align-items: center; gap: 8px; }
header {
  flex: none; margin-inline: var(--inset); padding-block: 10px; border-bottom: 1px solid var(--line);
}
.book { color: var(--link-color); width: 22px; margin-right: 2px; }
.heading { flex: 1; display: grid; line-height: 1.5; }
header strong { font-size: 18px; font-weight: 650; }
header button:first-child { margin-left: -10px; }
header button:last-child { margin-right: -10px; color: var(--ink-secondary); }
header button:focus-visible { outline-offset: -5px; border-radius: 50%; }
small { font-size: 13px; color: var(--ink-secondary); }
.practice > p { padding: 8px var(--inset) 14px; max-height: 25vh; overflow: auto; }
.conditions, .formula { margin: 0; min-width: 0; overflow-x: auto; }
.conditions { white-space: pre-wrap; }
pre.conditions { padding: 12px; border-radius: 12px; background: var(--bg-subtle); font-size: 14px; }
.closedBook { backdrop-filter: blur(18px); -webkit-backdrop-filter: blur(18px); }
fieldset, form, .feedback, .choices { display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; min-width: 0; border: 0; margin: 0; padding: 0; }
h2, p { margin: 0; }
h2 { font-size: 18px; line-height: 1.5; text-wrap: balance; }
.meta, label, details { color: var(--ink-secondary); font-size: 14px; }
details p { margin: 6px 0 10px; }
.body :deep(summary) {
  cursor: pointer; display: flex; align-items: center; justify-content: space-between; min-height: 44px;
  gap: 10px; color: var(--ink-secondary); line-height: 1.5; list-style: none;
}
.body :deep(summary::-webkit-details-marker) { display: none; }
.body :deep(summary::after) {
  content: ''; flex: none; width: 7px; height: 7px; margin-right: 6px;
  border: solid currentColor; border-width: 0 1.5px 1.5px 0; transform: rotate(-45deg);
}
.body :deep(details[open] > summary::after) { transform: rotate(45deg); }
.body :deep(summary:hover) { color: var(--link-color); }
.actions { flex-wrap: wrap; }
button, .option {
  font: inherit; font-size: 14px; color: inherit; cursor: pointer; min-height: 44px; min-width: 44px;
  display: inline-flex; align-items: center; justify-content: center; gap: 6px; padding: 6px 10px;
  background: transparent; border: 0; border-radius: 14px; overflow-wrap: anywhere;
}
.option { background: var(--tile); border: 1px solid var(--line); width: 100%; text-align: left; justify-content: space-between; padding: 10px 14px; }
label.option { color: var(--ink-primary); justify-content: flex-start; }
details .option { margin-bottom: 6px; flex-wrap: wrap; }
button:enabled:hover, label.option:hover { background: var(--bg-hover); }
button:disabled { opacity: .55; cursor: default; }
button svg, .feedback svg { width: 18px; height: 18px; flex-shrink: 0; }
.primary, .next { font-weight: 600; padding-inline: 16px; background: var(--accent-soft); color: var(--link-color); }
button.primary { background: var(--link-color); color: var(--ink-inverse); box-shadow: var(--glass-highlight-subtle); }
button.primary:enabled:hover { background: var(--link-hover); }
.lesson { padding: 12px 16px; border-radius: 14px; background: var(--bg-subtle); }
.lesson > strong { color: var(--link-color); }
.feedback { gap: 5px; background: var(--accent-soft); padding: 14px 16px; border-radius: 14px; }
.feedback strong { color: var(--link-color); }
.matched { background: var(--success-soft); }
.matched strong { color: var(--success); }
.conflict { background: var(--warn-soft); }
.conflict strong { color: var(--warn); }
input:not([type]), textarea {
  width: 100%; min-width: 0; min-height: 48px; padding: 10px 14px; resize: vertical;
  border: 1px solid color-mix(in srgb, var(--ink-secondary) 48%, transparent); border-radius: 12px;
  background: var(--bg-surface); color: inherit; font: inherit; font-size: 16px;
}
input::placeholder, textarea::placeholder { color: var(--ink-secondary); opacity: .8; }
input, textarea { accent-color: var(--accent-color); }
:focus-visible { outline: 2px solid var(--accent-color); outline-offset: 1px; }
[role=alert], .withdraw { color: var(--danger); }
label.option:has(:checked) {
  background: var(--accent-soft); border-color: var(--accent-color);
}
.recent {
  background: linear-gradient(115deg, var(--accent-soft), transparent), var(--tile);
  border: 1px solid color-mix(in srgb, var(--accent-color) 24%, transparent); border-radius: 16px;
  margin-bottom: 6px; padding-right: 16px;
}
.resume { flex: 1; flex-direction: column; gap: 2px; padding: 12px 16px; text-align: left; align-items: flex-start; }
.resume strong { display: flex; align-items: center; font-size: 18px; }
.resume small { text-wrap: balance; }
.resume svg { color: var(--link-color); }
.recent .primary { flex-shrink: 0; max-width: 44%; }
.tools { color: var(--link-color); font-weight: 550; }
.tools button { flex: 1 1 auto; }
.records, .record-actions, .task-actions, fieldset > details { border-top: 1px solid var(--line); }
.records, fieldset > details + details { margin-top: -8px; }
.task-actions, .record-actions { padding-top: 8px; }
.task-actions { justify-content: center; }
.feedback + .task-actions { border-top: 0; padding-top: 0; justify-content: flex-start; }
.context { white-space: pre-wrap; line-height: 1.8; margin-bottom: 8px; }
.question { margin-bottom: 4px; }
.choices { gap: 8px; }
.help { justify-content: space-evenly; gap: 2px; color: var(--ink-secondary); }
input:is([type=radio], [type=checkbox]) { appearance: auto; width: 17px; height: 17px; flex: none; margin: 0; }
@media (max-width: 520px) {
  .recent { gap: 2px; padding-right: 10px; }
  .resume { padding: 10px 8px 10px 12px; }
  .recent .primary { padding-inline: 10px; }
  .actions { gap: 4px; }
  .actions button { padding-inline: 6px; font-size: 13px; }
  .actions .primary { flex-basis: 100%; }
  .feedback + .task-actions { justify-content: space-evenly; }
}
@media (max-width: 360px) {
  header { padding-block: 6px; }
  .body { padding-block: 12px; }
  .resume { padding: 8px 3px 8px 10px; }
  .resume small { font-size: 12px; }
  .tools button { flex-basis: 100%; }
}
</style>
