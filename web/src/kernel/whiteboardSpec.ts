/**
 * Next-Gen Interactive Whiteboard Pedagogical & Visual Specification
 * Synthesizes Vibe Learning's evidence-backed multimedia pedagogy
 * (https://github.com/Tasihi89/vibe-learning, MIT License; grounded in
 * Mayer, Fiorella, Bisra, Dunlosky, Ainsworth) with im 小明's
 * conversation-grounded studio.
 */

import whiteboardTeaching from '../../../internal/kernel/actor/whiteboard/teaching.md?raw'

import studioGuide from '../../../internal/kernel/actor/whiteboard/studio.md?raw'

export const WHITEBOARD_ANSWER_SPEC = whiteboardTeaching.trim() + '\n\n' + studioGuide.trim()

const STUDIO_REQUEST = `# 白板教学回答格式（NDJSON）
请调用 whiteboard_guide（kind="studio"）获取规范，直接输出 NDJSON，不调用白板渲染工具。若工具不可用，每行输出一个 {"t":"text","md":"..."} 或 {"t":"view","kind":"draw","title":"...","topics":["..."],"topic":"...","svg":"..."}，不用代码围栏。`

export const WHITEBOARD_FOLLOWUP_HEADER = `# 白板教学续讲（沿用首轮 NDJSON 白板规范）
严格只输出 NDJSON 行（{"t":"text","md":"..."} / {"t":"view","kind":"..."}），禁止外包 \`\`\` 代码块；正文 ≤ 4 句且不与图重复；同一例子沿用前图的对象、颜色和布局。遵守 \`data-step\`/\`data-say\` 与 CSS 语义色变量。`

export const RETELL_SPEC_APPENDIX = `
## 当前任务：费曼复述检验
先核对原讲解的前提和推导。原讲解有误就先修正它。允许等价说法，只根据学习者实际说出的关系反馈，不按篇幅评分，不推断长期掌握程度。
- 未提到的内容保持未知。如果同一结果能由不同思路得到，只用一行 text 追问一个能区分它们的小变化，保留定义和必要条件，等他回答。
- 有明确分歧时，先用一两句 text 指出成立的部分和第一处分歧。用 draw 画出他实际描述的模型，红色标出冲突。需要对照时再画一张 draw，沿用对象和布局，仅用黄色高亮改动处并解释原因。
- 推理成立时简短确认依据即可。若他要继续，只换一个条件让他预测，先不揭晓。`

export interface VisualContinuityItem {
  title?: string
  alt?: string
  kind?: string
  stepsSummary?: string
}

const continuityLimit = 4

export function formatContinuityBlock(items: VisualContinuityItem[]): string {
  if (!items.length) return ''
  const lines = items.slice(-continuityLimit).map((it, idx) => {
    const parts = [`#${idx + 1} [${it.kind || 'view'}]`]
    if (it.title) parts.push(`「${it.title}」`)
    if (it.alt) parts.push(it.kind === 'graph' ? `关系参考：${it.alt}` : `画面/比喻：${it.alt}`)
    if (it.stepsSummary) parts.push(`要点：${it.stepsSummary}`)
    return '- ' + parts.join(' ')
  })
  return `【此前已画过的白板（供定位上次讲到哪一步）】\n${lines.join('\n')}`
}

export function buildInitialWhiteboardPrompt(params: {
  quote: string
  surroundingContext?: string
  sourceTitle?: string
}): string {
  const sections = [
    STUDIO_REQUEST,
    params.sourceTitle ? `【来源对话主题】\n${params.sourceTitle}` : '',
    params.surroundingContext
      ? `【来源上下文（帮助你精准理解选中片段所指的具体架构/语境，不要偏题）】\n${params.surroundingContext.slice(0, 1800)}`
      : '',
    `【学习者划选并希望用白板讲透的内容】\n${params.quote}`,
    '请严格按上述【白板教学回答格式】只输出 NDJSON 行。讲解时用具体例子演示关键一步，按本轮问题选图，来源只作参考。若选段包含多个概念且未要求全景或对比，本轮只讲第一个必要概念。',
  ]
  return sections.filter(Boolean).join('\n\n')
}

export function buildFollowUpWhiteboardPrompt(params: {
  question: string
  continuity: VisualContinuityItem[]
  anchorQuote?: string
  currentTopic?: string
  mode?: 'normal' | 'quiz' | 'analogy' | 'interactive'
}): string {
  const sections = [
    WHITEBOARD_FOLLOWUP_HEADER,
    formatContinuityBlock(params.continuity),
    params.anchorQuote ? `【学习者刚刚在白板里划选了这一段来追问】\n${params.anchorQuote}` : '',
  ]
  if (params.currentTopic && params.continuity.length) {
    sections.push(`【当前主线】${JSON.stringify(params.currentTopic)}。补讲时沿用该 topic。明确进入下一概念时才更新主图的 topic。`)
  }
  if (params.mode === 'quiz') {
    sections.push(
      `【当前模式：反事实考考我】\n围绕上面已讲过的模型，出 1 道高质量的「换个条件预测结果」场景题（使用 \`kind: "quiz"\`），可配一张精简的前后状态提示图，先别直接把答案写在正文里。`,
    )
  } else if (params.mode === 'analogy') {
    sections.push(
      `【当前模式：换个角度 / 生活类比】\n换一个更直觉的日常类比或具体执行剖面重新解释上面的核心机制：先用 \`kind: "analogy"\`（必须明确写出类比失效边界 \`breaks\`），再配一张对应的 \`draw\` 或 \`steps\` 图。`,
    )
  } else if (params.mode === 'interactive') {
    sections.push(
      `【当前模式：动手交互实验】\n围绕上面已讲过的核心机制，做一个可直接拖动滑块/旋钮并实时看到可视化曲线或状态变化的 \`kind: "interactive"\` 交互实验白板（提供 2~3 个典型预设按钮、实时量化指标与清晰物理/算法直觉，完全自包含零外链）。`,
    )
  } else {
    if (params.continuity.slice(-continuityLimit).some(item => item.kind === 'graph')) {
      sections.push('从图谱转入讲解时，用具体例子演示关键一步。只有明确要求图谱、关系全景或先修路线时才以图谱为主。')
    }
    sections.push('本轮只解决一个问题。追问某处时优先解释划选部分，沿用原例补出缺的一步，讲清就停。若卡点不明，只问一个具体问题。明确要继续时，接着上次的结论往前推一步。每页最多新增 3 个符号，分清数值与数量。')
    sections.push(`【学习者继续追问】\n${params.question}`)
  }
  sections.push('严格只输出 NDJSON 行，不要用 ``` 代码块包裹，文字 ≤ 4 句。')
  return sections.filter(Boolean).join('\n\n')
}

export function buildRetellWhiteboardPrompt(params: {
  learnerRetell: string
  observe?: boolean
  originalSummary: string
  continuity: VisualContinuityItem[]
}): string {
  return [
    WHITEBOARD_FOLLOWUP_HEADER,
    RETELL_SPEC_APPENDIX,
    params.observe ? '仅在复述中有具体分歧时，用一行 text 说出待核对的推测，并附 probe（换一个条件就能区分两种理解的问题）和可选 related（一个与分歧相关的概念名）。例如 {"t":"text","md":"你可能在数不同的读数，也可能在数栏位。","probe":"两个读数都相同时要填几栏？","related":"字段数量"}。不要复述隐私信息，不给能力评级。' : '',
    formatContinuityBlock(params.continuity),
    params.originalSummary ? `【原始白板讲解要点（供核对，可能有误）】\n${params.originalSummary.slice(0, 2000)}` : '',
    `【学习者凭记忆的复述】\n${params.learnerRetell}`,
    '请严格按「费曼复述检验」规范只输出 NDJSON 行，不要用 ``` 代码块包裹。',
  ]
    .filter(Boolean)
    .join('\n\n')
}
