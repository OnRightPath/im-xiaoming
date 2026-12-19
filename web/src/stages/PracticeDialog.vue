<script setup lang="ts">
import { ref } from 'vue'
import { ArrowLeft, ArrowRight, CalendarPlus, Lightbulb, X } from 'lucide-vue-next'
import { renderMathText, renderTexBlock } from '@/kernel/markdown'
import { useScratchStore } from '@/stores/scratchStore'
import { useModalDialog } from '@/utils/useModalDialog'
import type { PracticeSeed } from '@/stores/stageStore'
import { t } from '@/i18n'
import type { Episode } from '@/learning/episode'
import TaskHistory from '@/learning/TaskHistory.vue'
import KnowledgePanel from './KnowledgePanel.vue'
import { usePractice } from './usePractice'

const props = defineProps<{ seed: PracticeSeed }>()
const emit = defineEmits<{ close: [] }>()
const close = () => emit('close')
const dialog = ref<HTMLElement | null>(null)
useModalDialog({ containerRef: dialog, onDismiss: close })
const { current, history, before, answer, assisted, busy, error, stop, preview, draw, last, submitted,
  recipient, show, start, change, ask, send, schedule, act, more } = usePractice(props.seed, close)
const labels: Record<string, string> = {
  unaided: '本次首次作答正确，未记录到帮助', assisted: '看过提示、同题或得到帮助', conflict: '首次作答与题目条件不符',
  recognition: '从选项中辨认正确', demonstration: '固定示例正确，独立表现仍待确认', ambiguous: '结果吻合，思路仍无法区分', unknown: '尚未提交',
}
const topics = [
  ['axes', '按轴序填写形状'], ['fields', '数清记录的栏位'], ['compose', '判断输入形状（一）'],
  ['boundary', '判断输入形状（二）'], ['transfer', '换到仓库盘点'], ['layout', '从文件中取数'], ['cause', '区分相关与因果'], ['control', '辨认对照方法'],
]
const scratch = useScratchStore()
const thought = ref('')
const network = ref(!!props.seed.graphDraft)
const focus = ref('')
const candidate = ref<PracticeSeed>()
function reviewCandidate(e: Episode) {
  if (!e.hypothesis) return
  candidate.value = { ...props.seed, topic: e.topic, graphDraft: {
    statement: e.hypothesis.statement + '\n' + e.hypothesis.probe, related: e.hypothesis.related,
    source: t('待核对的推测') + ' · ' + e.hypothesis.reply,
  } }
  focus.value = ''
  network.value = true
}
const methods = { feedback: '只看反馈', hint: '看提示', example: '看例子' }
function back() {
  if (preview.value !== undefined) preview.value = undefined
  else if (current.value) show()
  else if (props.seed.graphDraft) close()
  else {
    network.value = false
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
    <section ref="dialog" role="dialog" aria-modal="true" :aria-label="t('学习练习')" tabindex="-1" class="practice">
      <header>
        <button v-if="network || current && !seed.agendaId || preview !== undefined" :disabled="busy" :aria-label="t('返回')" @click="back"><ArrowLeft /></button>
        <strong>{{ preview !== undefined ? t('带回对话') : current?.task.title || (network ? t('我的知识图谱') : t('我来试')) }}</strong>
        <button :aria-label="t('关闭')" @click="close"><X /></button>
      </header>
      <fieldset :disabled="busy">
        <template v-if="preview !== undefined">
          <p>{{ t('下方内容将进入普通对话，可以先修改。') }}</p>
          <textarea v-model="preview" :aria-label="t('问题')" rows="6" />
          <label><input type="checkbox" v-model="draw" />{{ t('请画图讲解') }}</label>
          <button class="primary" :disabled="!recipient || !preview.trim()" @click="send">{{ t('发送给 {0}', [recipient?.name || '—']) }}</button>
        </template>
        <KnowledgePanel v-else-if="network && !current" :seed="candidate || seed" :draft="thought" :can-ask="!!recipient" :initial="focus"
          @focus="focus = $event" @practice="start($event)" @ask="preview = $event" />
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
          <p class="meta">{{ current.saved ? t('已保存 · 仅此工作区') : t('临时练习 · 默认不保存') }}</p>
          <p>{{ current.task.context }}</p>
          <h2>{{ current.task.question }}</h2>
          <template v-if="!current.saved">
            <form @submit.prevent="answer.trim() && act('submit')">
              <template v-if="current.task.options">
                <label v-for="(option,i) of current.task.options" :key="option" class="option">
                  <input type="radio" v-model="answer" :value="String(i+1)" />{{ option }}
                </label>
              </template>
              <input v-else v-model="answer" :aria-label="t('我的答案')" autocomplete="off"
                :placeholder="current.task.format === 'number' ? t('填写一个数') : t('按顺序填写，用逗号分隔')" />
              <label v-if="!last && !current.repeat"><input type="checkbox" v-model="assisted" />{{ t('看过答案或有人帮我') }}</label>
              <div class="actions">
                <button type="submit" class="primary" :disabled="!answer.trim()">{{ t('核对') }}</button>
                <button type="button" v-if="!current.revealed && !current.steps.some(s => s.kind === 'example')" :class="{ next: current.coaching?.method === 'example' }" @click="act('example')">{{ t('看例子') }}</button>
                <button type="button" :class="{ next: current.coaching?.method === 'hint' }" v-if="!current.revealed && current.hints < 2" @click="act('hint')"><Lightbulb />{{ t('提示') }}</button>
                <button type="button" v-if="!current.revealed" @click="act('reveal')">{{ t('直接看答案') }}</button>
              </div>
            </form>
          </template>
          <div v-if="last" role="status" class="feedback">
            <strong v-if="last.answer">{{ last.answer }} · {{ last.result === 'conflict' ? t('再核对一下') : t('结果吻合') }}</strong>
            {{ last.text }}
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
          <p v-if="current.repeat && !submitted" class="meta">{{ t('这道题之前出现过，只作练习。') }}</p>
          <details v-if="current.steps.length > 1 || submitted">
            <summary>{{ t(labels[current.judgement]) }}</summary>
            <p v-for="s of current.steps" :key="s.id">{{ s.answer }} {{ s.assisted ? t('得到帮助后') : '' }} {{ s.text }}</p>
          </details>
          <details v-if="current.task.reason || last">
            <summary>{{ t('为什么这样教') }}</summary>
            <p>{{ last ? current.next.reason : current.task.reason }}</p>
          </details>
          <div class="actions">
            <button v-if="submitted && current.next.topic" class="next" @click="start('', current.task.id)">{{ t('接着试') }}<ArrowRight /></button>
            <button v-else-if="submitted" @click="close">{{ t('到这里') }}</button>
            <button @click="start(current.task.topic, current.task.id)">{{ t('换一题') }}</button>
            <button v-if="recipient && !current.saved" @click="ask">{{ t('问当前 Agent') }}</button>
          </div>
          <details v-if="submitted && !current.saved">
            <summary>{{ t('下次接着学') }}</summary>
            <p>{{ t('保存这道题的作答、帮助和时间，关联同类记录，供本人在此工作区续学和比较教法。撤回会停止使用，原日志仍保留。') }}</p>
            <button class="primary" @click="change('save')">{{ t('允许使用本次作答') }}</button>
          </details>
          <div v-if="current.saved" class="actions">
            <button v-if="!detached && !seed.agendaId" @click="schedule"><CalendarPlus />{{ t('安排复习') }}</button>
            <button v-if="current.judgement !== 'assisted'" @click="change('correct')">{{ t('那次有人帮我') }}</button>
            <button @click="change('withdraw')">{{ t('撤回这次记录') }}</button>
          </div>
        </template>
        <template v-else>
          <p v-if="stop" role="status">{{ stop }}</p>
          <template v-if="!seed.agendaId">
            <button v-if="recipient && seed.topic" class="option" @click="ask">{{ t('试试「{0}」', [seed.topic]) }}<ArrowRight /></button>
            <template v-if="history.length">
              <p class="meta">{{ t('上次练到') }}</p>
              <button class="option" @click="show(history[0])">{{ history[0].task.title }} · {{ t(labels[history[0].judgement]) }}<ArrowRight /></button>
            </template>
            <TaskHistory v-if="!detached" :workspace-id="seed.workspaceId" :can-ask="!!recipient"
              @close="close" @graph="reviewCandidate" @discuss="preview = $event" />
            <button @click="network = true">{{ t('我的知识图谱') }}<ArrowRight /></button>
            <p class="meta">{{ t('本地练习 · 不调用 Agent') }}</p>
            <button v-for="[id,title] of topics.slice(0,2)" :key="id" class="option" @click="start(id)">{{ t(title) }}<ArrowRight /></button>
            <details>
              <summary>{{ t('更多练习') }}</summary>
              <button v-for="[id,title] of topics.slice(2)" :key="id" class="option" @click="start(id)">{{ t(title) }}<ArrowRight /></button>
            </details>
            <button v-if="recipient && !seed.topic" @click="ask">{{ t('请当前 Agent 出题') }}</button>
            <details v-if="history.length || before">
              <summary>{{ t('查看或撤回学习记录') }}</summary>
              <button v-for="v of history" :key="v.task.id" class="option" @click="show(v)">
                {{ v.task.title }} · {{ new Date(v.steps[0].at).toLocaleString() }}
              </button>
              <button v-if="before" @click="more">{{ t('更早的记录') }}</button>
            </details>
          </template>
        </template>
      </fieldset>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-if="busy" class="meta">{{ t('正在处理…') }}</p>
    </section>
  </div>
</template>

<style scoped>
.practice-shade {
  position: fixed; inset: 0; z-index: 1500; background: var(--bg-scrim); display: grid; place-items: center;
  padding: max(12px,var(--safe-top,0px)) 12px max(12px,var(--safe-bottom,0px));
}
.practice {
  width: min(100%, 480px); min-width: 0; max-height: 100%; overflow: auto; overscroll-behavior: contain;
  padding: 0 clamp(14px, 4vw, 26px) 22px; border-radius: 24px; border: 1px solid var(--glass-popover-frosted-border);
  background: var(--glass-popover-frosted-bg), var(--bg-elevated); box-shadow: var(--glass-popover-frosted-shadow);
  color: var(--ink-primary); font-size: 15px; line-height: 1.6; overflow-wrap: anywhere;
}
header, .actions, label { display: flex; align-items: center; gap: 8px; }
header { padding: 10px 0; }
header strong { flex: 1; font-size: 17px; }
.conditions, .formula { margin: 0; min-width: 0; overflow-x: auto; }
.conditions { white-space: pre-wrap; }
pre.conditions { padding: 12px; border-radius: 12px; background: var(--bg-subtle); font-size: 14px; }
.closedBook { backdrop-filter: blur(18px); -webkit-backdrop-filter: blur(18px); }
fieldset, form, .feedback { display: grid; gap: 12px; min-width: 0; border: 0; margin: 0; padding: 0; }
h2, p { margin: 0; }
h2 { font-size: 18px; line-height: 1.5; }
.meta, label, details { color: var(--ink-secondary); font-size: 14px; }
details p { margin: 6px 0 10px; }
summary { cursor: pointer; line-height: 2.6; }
.actions { flex-wrap: wrap; }
button, .option {
  font: inherit; font-size: 14px; color: inherit; cursor: pointer; min-height: 44px; min-width: 44px;
  display: inline-flex; align-items: center; justify-content: center; gap: 6px; padding: 6px 10px;
  background: transparent; border: 0; border-radius: 14px; overflow-wrap: anywhere;
}
.option { background: var(--bg-hover); width: 100%; text-align: left; justify-content: space-between; padding: 10px 14px; }
label.option { justify-content: flex-start; }
details .option { margin-top: 5px; }
button:hover, label.option:hover { background: var(--bg-active); }
button:disabled { opacity: .55; cursor: default; }
button svg { width: 17px; height: 17px; flex-shrink: 0; }
.primary, .next { font-weight: 600; padding-inline: 18px; background: var(--accent-soft); color: var(--ink-primary); }
.feedback { gap: 4px; background: var(--accent-soft); padding: 14px; border-radius: 14px; }
input:not([type]), textarea {
  box-sizing: border-box; width: 100%; min-width: 0; min-height: 46px; padding: 10px 12px;
  border: 1px solid var(--glass-rim-border-side); border-radius: 12px; background: var(--bg-subtle); color: inherit; font: inherit; font-size: 16px;
}
input, textarea { accent-color: var(--accent-color); }
:focus-visible { outline: 2px solid var(--accent-color); outline-offset: 1px; }
[role=alert] { color: var(--danger); }
</style>
