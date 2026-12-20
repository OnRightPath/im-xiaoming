import { computed, provide, ref, watch, type InjectionKey, type Ref } from 'vue'
import { t as tr } from '@/i18n'
import type { TurnView } from './types'
import { extractVisualContinuity, splitTurnSegments, type WhiteboardData } from './whiteboard'
import { buildFollowUpWhiteboardPrompt } from './whiteboardSpec'

export type Drill = 'derive' | 'experiment' | 'example' | 'verify'
type Point = { key: string; step: number; draw?: boolean }
type LessonTurn = Pick<TurnView, 'id' | 'role' | 'status' | 'content'>
type Topic = { name: string; key?: string }
const sourceMarker = '\n【白板定位】'
const topicMarker = '\n【进入主线概念】'

export function drillQuestion(data: WhiteboardData, step: number, label: string, mode: Drill) {
  const page = data.steps[step - 1]
  const detail = (page?.say || page?.md || page?.title || data.alt || '').slice(0, 400)
  const where = data.kind === 'steps' ? tr('第 {0} 步', [step]) : ''
  const focus = label ? tr('，重点看「{0}」', [label]) : ''
  const action = {
    experiment: tr('请用可拖动的交互白板验证这里的变化，保留原例，实时显示结果。'),
    derive: tr('这里跳步了。请沿用原图，只补出这一步的推导，先说明从哪一步出发。'),
    example: tr('请换一个更熟悉的例子，只讲这一步，再对应回原图。'),
    verify: tr('请先核对这一步的图文、单位和前提。若有矛盾，先纠正再继续。信息不足时指出缺什么，暂缓判断我的理解。'),
  }[mode]
  return `「${data.title}」${where}${focus}\n${detail}\n${action}`
}

// Replay the journal, so opening the same lesson in another tab needs no extra persisted state.
export function lessonPath(turns: LessonTurn[]) {
  const topics: Topic[] = []
  const parents = new Map<string, Point>()
  const cardTopics = new Map<string, string>()
  let current = ''
  let target = ''
  let source: Point | undefined
  let branch = false
  for (const turn of turns) {
    if (turn.role === 'user') {
      const text = turn.content
      target = ''
      branch = /【当前模式：|【学习者凭记忆的复述】/.test(text)
      const last = text.slice(text.lastIndexOf('\n'))
      if (last.startsWith(sourceMarker)) {
        try {
          const point = JSON.parse(last.slice(sourceMarker.length))
          if (typeof point?.key === 'string' && Number.isInteger(point.step) && point.step > 0) {
            source = point
            current = cardTopics.get(point.key) || current
            branch = true
          }
        } catch { /* Older or truncated prompt. */ }
      } else if (last.startsWith(topicMarker)) {
        target = last.slice(topicMarker.length)
      }
      continue
    }
    if (turn.role !== 'assistant' || turn.status !== 'done') continue
    const segments = splitTurnSegments(turn.content, false)
    // Anchor the lesson to the explanation even if its reference map came first.
    let index = segments.findIndex(seg => seg.type === 'whiteboard' && seg.data.kind !== 'quiz' && seg.data.kind !== 'graph')
    if (index < 0) index = segments.findIndex(seg => seg.type === 'whiteboard' && seg.data.kind === 'graph')
    const first = segments[index]
    if (first?.type !== 'whiteboard') continue
    const data = first.data
    const origin = source
    const name = branch ? current : target || data.topic || current || data.topics?.[0] || data.title
    segments.forEach((seg, i) => {
      if (seg.type !== 'whiteboard') return
      const key = `${turn.id}:${i}`
      if (branch && origin) parents.set(key, origin)
      cardTopics.set(key, name)
    })
    if (branch) continue
    if (!topics.length) {
      for (const name of data.topics || []) topics.push({ name })
    }
    let row = topics.find(item => item.name === name)
    if (!row) {
      row = { name }
      topics.push(row)
    }
    row.key ||= `${turn.id}:${index}`
    if (current !== name || target) source = undefined
    current = name
  }
  return { topics, current, source, parents, cardTopics }
}

type Lesson = ReturnType<typeof createLesson>
export const lessonKey: InjectionKey<Lesson> = Symbol('whiteboard-lesson')

function createLesson(
  turns: Ref<TurnView[]>,
  busy: Ref<boolean>,
  send: (prompt: string) => Promise<void>,
  beforeJump: () => void,
) {
  const path = computed(() => lessonPath(turns.value))
  const cards = new Map<string, (step?: number) => void>()
  const pending = ref(false)
  const error = ref('')
  const disabled = computed(() => busy.value || pending.value)
  const cursor = ref<string>()
  const back = ref<Point | null>()
  const current = computed(() => cursor.value || path.value.current)
  const source = computed(() => back.value === undefined ? path.value.source : back.value)
  watch(() => [turns.value[0]?.id, path.value.current, path.value.source?.key, path.value.source?.step] as const,
    (now, prev) => {
      if (now.some((v, i) => v !== prev[i])) {
        cursor.value = undefined
        back.value = undefined
        error.value = ''
      }
    })

  async function request(question: string, marker: string, context: string, topic = current.value) {
    if (disabled.value) return
    pending.value = true
    error.value = ''
    try {
      const prior = turns.value.filter(t => t.role === 'assistant').slice(-4).map(t => t.content)
      const prompt = buildFollowUpWhiteboardPrompt({
        question, currentTopic: topic, continuity: extractVisualContinuity(prior),
      })
      await send([prompt, context, marker].join('\n'))
      cursor.value = undefined
      back.value = undefined
    } catch {
      error.value = tr('发送失败，请重试')
    } finally {
      pending.value = false
    }
  }

  function drill(point: Point, question: string, data: WhiteboardData, mode: Drill) {
    const context = [
      '这是局部答疑，保留当前主线。定位信息只用于返回，不要复述。',
      data.alt?.slice(0, 400),
      mode === 'experiment'
        ? '输出一个 kind="interactive" 视图。html 自包含、无外链，手机上可单指拖动，图形随宽度缩放，提供重置。'
        : mode === 'verify' ? '把图文疑问当作待核对的材料问题，不据此推断学习者能力。'
        : '只用一张图，按已知条件、缺失的中间步骤和结果讲解。',
    ].filter(Boolean).join('\n')
    return request(question, sourceMarker.trim() + JSON.stringify(point), context, path.value.cardTopics.get(point.key))
  }

  function jump(key: string, step?: number) {
    const show = cards.get(key)
    if (!show) {
      error.value = tr('原图尚未加载，请稍后再试')
      return false
    }
    beforeJump()
    error.value = ''
    show(step)
    return true
  }

  function select(topic: Topic) {
    if (topic.key) {
      if (jump(topic.key)) {
        cursor.value = topic.name
        back.value = null
      }
    } else {
      void request(tr('继续主线，讲讲「{0}」。', [topic.name]), topicMarker.trim() + topic.name,
        '只讲指定的一个概念。把末行的概念名原样写入主图的 topic。')
    }
  }

  function resume() {
    const point = source.value
    if (!point || !jump(point.key, point.step)) return
    back.value = path.value.parents.get(point.key) || null
    cursor.value = path.value.cardTopics.get(point.key)
  }

  return { path, current, source, cards, disabled, error, select, resume, drill }
}

export function provideWhiteboardLesson(...args: Parameters<typeof createLesson>) {
  const lesson = createLesson(...args)
  provide(lessonKey, lesson)
  return lesson
}
