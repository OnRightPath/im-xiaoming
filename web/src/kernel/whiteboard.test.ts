import { describe, expect, it } from 'vitest'
import {
  MAX_WHITEBOARD_SVG_CHARS,
  extractTeachingSummary,
  extractVisualContinuity,
  repairPartialJson,
  splitTurnSegments,
  stampSvgStepClasses,
} from './whiteboard'
import {
  WHITEBOARD_ANSWER_SPEC,
  WHITEBOARD_FOLLOWUP_HEADER,
  buildFollowUpWhiteboardPrompt,
  buildInitialWhiteboardPrompt,
  buildRetellWhiteboardPrompt,
} from './whiteboardSpec'
import { sanitizeSVG } from './markdown'

describe('Next-Gen Whiteboard Teaching Engine Parser', () => {
  it('parses native NDJSON stream with steps, draw, compare, and quiz views', () => {
    const raw = [
      '{"t":"text","md":"**事件溯源**的核心规律：状态永远从不可变事件流投影而来。"}',
      '{"t":"view","kind":"steps","title":"命令到投影的三步","alt":"水管到蓄水池的模型","steps":[{"say":"命令进入校验"},{"say":"追加事件日志"},{"say":"投影更新视图"}],"svg":"<svg viewBox=\\"0 0 600 320\\"><g data-say=\\"1\\"><text x=\\"20\\" y=\\"30\\">命令进入校验</text></g><g data-step=\\"2\\"><rect x=\\"10\\" y=\\"50\\" width=\\"120\\" height=\\"40\\"/></g><rect data-step=\\"2-2\\" x=\\"8\\" y=\\"48\\" width=\\"124\\" height=\\"44\\"/></svg>"}',
      '{"t":"view","kind":"compare","title":"可变表 vs 事件流","items":[{"name":"传统更新"},{"name":"事件溯源"}],"rows":[{"aspect":"可回滚性","values":["覆盖后丢失","随时重放恢复"]}],"bottom":"审计与回滚天然内建。"}',
      '{"t":"view","kind":"quiz","title":"预测一下","question":"如果删掉投影缓存，系统会丢数据吗？","hint":"想一想状态从哪里算出来","answer":"不会，只需从事件日志重放即可重建全部状态。"}',
    ].join('\n')

    const segs = splitTurnSegments(raw, false)
    expect(segs).toHaveLength(4)
    expect(segs[0].type).toBe('markdown')
    expect(segs[1].type).toBe('whiteboard')
    expect(segs[2].type).toBe('whiteboard')
    expect(segs[3].type).toBe('whiteboard')

    if (segs[1].type === 'whiteboard') {
      expect(segs[1].data.kind).toBe('steps')
      expect(segs[1].data.steps).toHaveLength(3)
      expect(segs[1].data.alt).toContain('蓄水池')
    }
    if (segs[3].type === 'whiteboard') {
      expect(segs[3].data.kind).toBe('quiz')
      expect(segs[3].data.answer).toContain('重放')
    }

    const continuity = extractVisualContinuity([raw])
    expect(continuity).toHaveLength(3)
    expect(continuity[0].alt).toBe('水管到蓄水池的模型')

    const summary = extractTeachingSummary([raw])
    expect(summary).toContain('命令进入校验')
    expect(summary).toContain('审计与回滚天然内建')
  })

  it('repairs partial streaming NDJSON live so text and steps appear mid-generation', () => {
    const partial =
      '{"t":"text","md":"核心规律是先记账再更新。"}\n{"t":"view","kind":"steps","title":"流式白板","steps":[{"say":"第一步"},{"say":"第二步"}],"svg":"<svg viewBox=\\"0 0 600 200\\"><rect x=\\"10\\" y=\\"10\\" width=\\"100\\" height=\\"40\\"/>'
    const repaired = repairPartialJson(partial.split('\n')[1])
    expect(repaired?.kind).toBe('steps')
    expect(repaired?.steps).toHaveLength(2)

    const segs = splitTurnSegments(partial, true)
    expect(segs).toHaveLength(2)
    expect(segs[0].type).toBe('markdown')
    expect(segs[1].type).toBe('whiteboard')
    if (segs[1].type === 'whiteboard') {
      expect(segs[1].data.streaming).toBe(true)
      expect(segs[1].data.steps).toHaveLength(2)
    }
  })

  it('unwraps accidental ```json fences around NDJSON output', () => {
    const fenced = '```json\n{"t":"text","md":"直击本质。"}\n{"t":"view","kind":"cause","title":"因果链","chain":[{"text":"A"},{"text":"B"}],"flip":"没有A就没有B"}\n```'
    const segs = splitTurnSegments(fenced, false)
    expect(segs).toHaveLength(2)
    expect(segs[1].type).toBe('whiteboard')
    if (segs[1].type === 'whiteboard') {
      expect(segs[1].data.kind).toBe('cause')
    }
  })

  it('preserves data-step / data-say attributes and scopes marker IDs in sanitizeSVG', () => {
    const rawSvg =
      '<svg viewBox="0 0 600 200" width="600" height="200"><defs><marker id="arrow" viewBox="0 0 10 10"><path d="M0 0L10 5L0 10z"/></marker></defs><g data-step="2-3"><line x1="0" y1="0" x2="100" y2="0" marker-end="url(#arrow)"/></g><g data-say="2"><text x="10" y="20">讲解</text></g><script>alert(1)</script></svg>'
    const clean = sanitizeSVG(rawSvg)
    expect(clean).not.toContain('<script')
    expect(clean).not.toContain('width="600"')
    expect(clean).toContain('data-step="2-3"')
    expect(clean).toContain('data-say="2"')
    expect(clean).toMatch(/id="wb\d+-arrow"/)
    expect(clean).toMatch(/url\(#wb\d+-arrow\)/)
  })

  it('stays backward compatible with legacy <im-xiaoming-whiteboard> tags', () => {
    const raw = `先看整体结构：

<im-xiaoming-whiteboard title="事件流转">
{"steps":[{"title":"输入","say":"命令进入"},{"title":"落盘","say":"写入日志"}],"svg":"<svg viewBox=\\"0 0 600 200\\"><g data-step=\\"1\\"><rect/></g></svg>"}
</im-xiaoming-whiteboard>

这就是核心机制。`
    const segs = splitTurnSegments(raw, false)
    expect(segs).toHaveLength(3)
    expect(segs[0].type).toBe('markdown')
    expect(segs[1].type).toBe('whiteboard')
    if (segs[1].type === 'whiteboard') {
      expect(segs[1].data.kind).toBe('steps')
      expect(segs[1].data.title).toBe('事件流转')
      expect(segs[1].data.steps).toHaveLength(2)
    }
    expect(segs[2].type).toBe('markdown')
  })

  it('shows pending card while legacy whiteboard tag is still streaming', () => {
    const segs = splitTurnSegments('讲解如下：\n<im-xiaoming-whiteboard title="架构图">{"steps":[', true)
    expect(segs).toHaveLength(2)
    expect(segs[0].type).toBe('markdown')
    expect(segs[1].type).toBe('whiteboard_pending')
  })

  it('streams inline <im-xiaoming-whiteboard> views progressively once steps or SVG arrive', () => {
    const partial =
      '核心结论在此。\n<im-xiaoming-whiteboard title="研究路径">{"kind":"steps","steps":[{"say":"第一步建模"},{"say":"第二步拆解"}],"svg":"<svg viewBox=\\"0 0 600 360\\"><g data-say=\\"1\\"><text style=\\"fill:var(--ink)\\">第一步'
    const segs = splitTurnSegments(partial, true)
    expect(segs).toHaveLength(2)
    expect(segs[0].type).toBe('markdown')
    expect(segs[1].type).toBe('whiteboard')
    if (segs[1].type === 'whiteboard') {
      expect(segs[1].data.streaming).toBe(true)
      expect(segs[1].data.kind).toBe('steps')
      expect(segs[1].data.title).toBe('研究路径')
      expect(segs[1].data.steps).toHaveLength(2)
    }
  })

  it('parses structured kinds inside inline <im-xiaoming-whiteboard> tags and keeps CSS vars in sanitizeSVG', () => {
    const raw = `<im-xiaoming-whiteboard title="方案对比">
{"kind":"compare","items":[{"name":"A"},{"name":"B"}],"rows":[{"aspect":"延迟","values":["低","高"]}],"bottom":"选 A"}
</im-xiaoming-whiteboard>`
    const segs = splitTurnSegments(raw, false)
    expect(segs).toHaveLength(1)
    expect(segs[0].type).toBe('whiteboard')
    if (segs[0].type === 'whiteboard') {
      expect(segs[0].data.kind).toBe('compare')
      expect(segs[0].data.bottom).toBe('选 A')
    }

    const svgWithVars =
      '<svg viewBox="0 0 600 240"><rect x="10" y="10" width="120" height="50" style="fill:var(--accent-soft);stroke:var(--accent);stroke-width:2"/></svg>'
    const clean = sanitizeSVG(svgWithVars)
    expect(clean).toContain('var(--accent-soft)')
    expect(clean).toContain('var(--accent)')
  })

  it('parses inline raw HTML interactive whiteboards without JSON escaping', () => {
    const raw = `拖动下面的 Kp/Ki/Kd 旋钮感受闭环响应：

<im-xiaoming-whiteboard kind="interactive" title="PID 闭环调参台" height="460">
<div id="pid"><input type="range" id="kp" min="0" max="5" step="0.1" value="1.2" /><canvas id="c" width="520" height="240"></canvas></div>
<script>console.log('pid ready')</script>
</im-xiaoming-whiteboard>`
    const segs = splitTurnSegments(raw, false)
    expect(segs).toHaveLength(2)
    expect(segs[1].type).toBe('whiteboard')
    if (segs[1].type === 'whiteboard') {
      expect(segs[1].data.kind).toBe('interactive')
      expect(segs[1].data.title).toBe('PID 闭环调参台')
      expect(segs[1].data.height).toBe(460)
      expect(segs[1].data.html).toContain('<input type="range"')
      expect(segs[1].data.html).toContain("<script>console.log('pid ready')</script>")
    }
  })

  it('parses NDJSON interactive views and keeps them pending while streaming', () => {
    const partial =
      '{"t":"text","md":"亲手调节 Kp/Ki/Kd 看超调变化。"}\n{"t":"view","kind":"interactive","title":"PID 仿真","height":420,"html":"<canvas></canvas><script>const x ='
    const streamSegs = splitTurnSegments(partial, true)
    expect(streamSegs).toHaveLength(2)
    expect(streamSegs[1].type).toBe('whiteboard_pending')

    const complete =
      '{"t":"text","md":"亲手调节 Kp/Ki/Kd 看超调变化。"}\n{"t":"view","kind":"interactive","title":"PID 仿真","height":420,"html":"<canvas></canvas><script>draw()</script>"}'
    const doneSegs = splitTurnSegments(complete, false)
    expect(doneSegs).toHaveLength(2)
    expect(doneSegs[1].type).toBe('whiteboard')
    if (doneSegs[1].type === 'whiteboard') {
      expect(doneSegs[1].data.kind).toBe('interactive')
      expect(doneSegs[1].data.height).toBe(420)
      expect(doneSegs[1].data.html).toContain('draw()')
    }
  })

  it('keeps inline raw HTML interactive whiteboard pending while streaming', () => {
    const partial =
      '试试这个 PID 实验：\n<im-xiaoming-whiteboard kind="interactive" title="PID 实验室" height="440">\n<div><canvas></canvas><script>const kp = 1'
    const segs = splitTurnSegments(partial, true)
    expect(segs).toHaveLength(2)
    expect(segs[1].type).toBe('whiteboard_pending')
    if (segs[1].type === 'whiteboard_pending') {
      expect(segs[1].title).toContain('PID 实验室')
    }
  })

  it('preserves leading, interleaved, and trailing prose around NDJSON blocks including braces', () => {
    const raw = [
      '集合 {a, b} 的映射关系如下：',
      '{"t":"text","md":"核心是单射到满射。"}',
      '中间再补充一句提示。',
      '{"t":"view","kind":"cause","title":"因果链","chain":[{"text":"输入"},{"text":"输出"}]}',
      '最后总结一句。',
    ].join('\n')

    const segs = splitTurnSegments(raw, false)
    expect(segs).toHaveLength(5)
    expect(segs[0]).toEqual({ type: 'markdown', text: '集合 {a, b} 的映射关系如下：' })
    expect(segs[1]).toEqual({ type: 'markdown', text: '核心是单射到满射。' })
    expect(segs[2]).toEqual({ type: 'markdown', text: '中间再补充一句提示。' })
    expect(segs[3].type).toBe('whiteboard')
    expect(segs[4]).toEqual({ type: 'markdown', text: '最后总结一句。' })
  })

  it('unwraps fenced NDJSON even when preceded by intro prose', () => {
    const raw = [
      '好的，请看白板：',
      '```json',
      '{"t":"text","md":"核心规律在此。"}',
      '{"t":"view","kind":"compare","title":"对比","items":[{"name":"A"},{"name":"B"}],"rows":[{"aspect":"速度","values":["快","慢"]}]}',
      '```',
    ].join('\n')

    const segs = splitTurnSegments(raw, false)
    expect(segs).toHaveLength(3)
    expect(segs[0]).toEqual({ type: 'markdown', text: '好的，请看白板：' })
    expect(segs[1]).toEqual({ type: 'markdown', text: '核心规律在此。' })
    expect(segs[2].type).toBe('whiteboard')
  })

  it('ignores whiteboard tags inside fenced code blocks and inline code spans', () => {
    const docExample = [
      '你可以参考下面示例：',
      '',
      '```html',
      '<im-xiaoming-whiteboard kind="interactive" title="示例">',
      '<script>alert(1)</script>',
      '</im-xiaoming-whiteboard>',
      '```',
      '',
      '正文中提到 `<im-xiaoming-whiteboard title="行内">` 也不应触发白板渲染。',
    ].join('\n')

    const completeSegs = splitTurnSegments(docExample, false)
    expect(completeSegs).toHaveLength(1)
    expect(completeSegs[0].type).toBe('markdown')

    const streamingInline = '提到 `<im-xiaoming-whiteboard title="行内">` 后继续输出文字'
    const streamingSegs = splitTurnSegments(streamingInline, true)
    expect(streamingSegs).toHaveLength(1)
    expect(streamingSegs[0].type).toBe('markdown')
  })

  it('unwraps dedicated ```whiteboard fences without leaving stray backticks', () => {
    const raw = [
      '```whiteboard',
      '<im-xiaoming-whiteboard title="洁净解包">',
      '{"kind":"draw","title":"洁净解包","svg":"<svg viewBox=\\"0 0 400 200\\"><rect x=\\"10\\" y=\\"10\\" width=\\"80\\" height=\\"40\\"/></svg>"}',
      '</im-xiaoming-whiteboard>',
      '```',
    ].join('\n')

    const segs = splitTurnSegments(raw, false)
    expect(segs).toHaveLength(1)
    expect(segs[0].type).toBe('whiteboard')
  })

  it('rejects oversized SVGs in sanitizeSVG', () => {
    const huge = `<svg viewBox="0 0 600 400"><path d="${'M0 0 '.repeat(Math.ceil(MAX_WHITEBOARD_SVG_CHARS / 4))}"/></svg>`
    expect(huge.length).toBeGreaterThan(MAX_WHITEBOARD_SVG_CHARS)
    expect(sanitizeSVG(huge)).toBe('')
  })

  it('stamps st-off and st-said classes accurately before DOM mount', () => {
    const svg =
      '<svg viewBox="0 0 600 200"><g data-say="1"><text>s1</text></g><g class="box" data-step="2"><rect/></g><rect data-step="2-2" x="1" /><g data-say="2"><text>s2</text></g></svg>'

    const step1 = stampSvgStepClasses(svg, 1)
    expect(step1).toContain('<g data-say="1">')
    expect(step1).toContain('<g class="box st-off" data-step="2">')
    expect(step1).toContain('<rect data-step="2-2" x="1" class="st-off" />')
    expect(step1).toContain('<g data-say="2" class="st-off">')

    const step3 = stampSvgStepClasses(svg, 3)
    expect(step3).toContain('<g data-say="1" class="st-said">')
    expect(step3).toContain('<g class="box" data-step="2">')
    expect(step3).toContain('<rect data-step="2-2" x="1" class="st-off" />')
    expect(step3).toContain('<g data-say="2" class="st-said">')
  })

  it('guides a multi-topic selection through one concept and keeps NDJSON examples parseable', () => {
    const quote = '矩阵乘法、维度追踪、查表、正交基、奇异值分解'
    const request = buildInitialWhiteboardPrompt({ quote })
    expect(request).toContain('whiteboard_guide')
    expect(request).not.toContain('每轮只讲一个新概念')
    const prompt = WHITEBOARD_ANSWER_SPEC
    expect(prompt).toContain('每轮只讲一个新概念')
    expect(prompt).toContain('每页最多新增 3 个符号')
    expect(prompt).toContain('数值与数量错开')
    expect(prompt).not.toMatch(/第一句就是答案|直接点破本质|并在最后附/)
    expect(request).toContain(`【学习者划选并希望用白板讲透的内容】\n${quote}\n\n请严格按`)
    const examples = prompt.split('\n').map(line => line.trim())
      .filter(line => line.startsWith('{"t":')).map(line => JSON.parse(line))
    expect(examples.filter(item => item.t === 'view').map(item => item.kind)).toEqual(
      expect.arrayContaining(['steps', 'draw', 'interactive', 'compare', 'formula', 'instance', 'cause', 'analogy', 'graph', 'quiz']),
    )
  })

  it('treats an earlier graph as reference for an explanation without changing explicit modes', () => {
    const question = '树模型怎样做预测？'
    const first = buildInitialWhiteboardPrompt({ quote: question, sourceTitle: '知识图谱' })
    expect(first).toContain('具体例子')
    expect(first).not.toContain('"kind":"graph"')
    const continuity = [{ kind: 'graph', title: '树模型', alt: '分支 到达 叶节点' }]
    const followUp = buildFollowUpWhiteboardPrompt({ question, continuity })
    expect(followUp).toContain('关系参考：分支 到达 叶节点')
    expect(followUp).toContain('具体例子')
    expect(followUp).toContain(question)
    const quiz = buildFollowUpWhiteboardPrompt({ question: '', continuity, mode: 'quiz' })
    expect(quiz).not.toContain('从图谱转入讲解')
    expect(quiz).toContain('kind: "quiz"')
  })

  it('isolates a question about a dimension from explicit quiz and experiment modes', () => {
    const params = {
      question: '为什么 B 个人 T 天后面还有个 2？',
      anchorQuote: '[B, T, 2]',
      continuity: [{ kind: 'draw', alt: '病历里一天的记录是 [2, 5]' }],
    }
    const prompt = buildFollowUpWhiteboardPrompt(params)
    expect(prompt).toContain(params.continuity[0].alt)
    expect(prompt).toContain(params.anchorQuote)
    expect(prompt).toContain('沿用原例补出缺的一步')
    expect(prompt).toContain(`【学习者继续追问】\n${params.question}\n\n严格只输出`)
    for (const mode of ['quiz', 'analogy', 'interactive'] as const) {
      const explicit = buildFollowUpWhiteboardPrompt({ ...params, mode, question: '' })
      expect(explicit).toContain(`kind: "${mode}"`)
      expect(explicit).not.toContain('沿用原例补出缺的一步')
    }
  })

  it('keeps follow-up and retell whiteboard prompts compact without duplicating full spec', () => {
    const followUp = buildFollowUpWhiteboardPrompt({
      question: '再讲讲第 2 步',
      continuity: [{ kind: 'steps', title: '事件流', alt: '水管模型' }],
    })
    expect(followUp.startsWith(WHITEBOARD_FOLLOWUP_HEADER)).toBe(true)
    expect(followUp).not.toContain(WHITEBOARD_ANSWER_SPEC)
    expect(followUp).toContain('【学习者继续追问】')

    const retell = buildRetellWhiteboardPrompt({
      learnerRetell: '我的理解是状态从日志算出来',
      originalSummary: '状态永远从不可变事件流投影而来',
      continuity: [{ kind: 'steps', title: '事件流' }],
    })
    expect(retell.startsWith(WHITEBOARD_FOLLOWUP_HEADER)).toBe(true)
    expect(retell).not.toContain(WHITEBOARD_ANSWER_SPEC)
    expect(retell).toContain('费曼复述检验')
    expect(retell).toContain('未提到的内容保持未知')
    expect(retell).toContain('原讲解有误就先修正它')
    expect(retell).not.toContain('作为评判基准')
  })

  it('keeps completed WhiteboardData object identity stable across subsequent streaming chunks', () => {
    const viewLine =
      '{"t":"view","kind":"compare","title":"稳定性测试","items":[{"name":"A"},{"name":"B"}],"rows":[{"aspect":"速度","values":["快","慢"]}]}'
    const chunk1 = `${viewLine}\n{"t":"text","md":"补充说明第一`
    const chunk2 = `${viewLine}\n{"t":"text","md":"补充说明第一段已经写完"}`

    const segs1 = splitTurnSegments(chunk1, true)
    const segs2 = splitTurnSegments(chunk2, false)
    expect(segs1[0].type).toBe('whiteboard')
    expect(segs2[0].type).toBe('whiteboard')
    if (segs1[0].type === 'whiteboard' && segs2[0].type === 'whiteboard') {
      expect(segs2[0].data).toBe(segs1[0].data)
    }

    const svg = '<svg viewBox="0 0 200 100"><defs><marker id="m1"><path d="M0 0L5 5"/></marker></defs><line x1="0" y1="0" x2="50" y2="50" marker-end="url(#m1)"/></svg>'
    const s1 = sanitizeSVG(svg)
    const s2 = sanitizeSVG(svg)
    expect(s1).toMatch(/id="wb\d+-m1"/)
    expect(s2).toMatch(/id="wb\d+-m1"/)
    expect(s1).not.toBe(s2)
  })
})
