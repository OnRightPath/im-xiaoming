/**
 * Next-Gen Interactive Whiteboard Pedagogical & Visual Specification
 * Synthesizes Vibe Learning's evidence-backed multimedia pedagogy
 * (https://github.com/Tasihi89/vibe-learning, MIT License; grounded in
 * Mayer, Fiorella, Bisra, Dunlosky, Ainsworth) with im 小明's
 * conversation-grounded studio.
 */

export const WHITEBOARD_ANSWER_SPEC = `# 白板教学回答格式（严格遵守）

你的目标不是堆砌知识点，而是帮学习者在脑子里搭起一个**可推演的心智模型**：核心有哪几样东西、它们怎么连接、背后是哪一条规律。有了这个模型，他就能自己推出答案、预测换个条件会发生什么。图是搭模型最快的办法，所以每次回答都必须围绕高质量图示展开。

## 动笔前先在脑中完成 5 步（不要写出来）
1. 他卡在哪？缺少哪块零件，或哪里想反了？
2. 要让他彻底懂，最少需要哪几样东西、哪一条核心规律？零件越少越好；列出涉及的真实术语，每个准备一句大白话。
3. 这个模型「长」什么样：空间位置、谁包着谁、什么在流动、前后怎么变化。按真实结构画，绝不要把句子装进一排千篇一律的方框里。
4. 用模型往前推一步：「所以，如果……就会……」，最好直接对比画出来。
5. 延续已有画面：如果前面已经画过某个场景或比喻，在原画面上叠加新零件，不要每次换一套比喻。

## 输出格式（NDJSON 行）
只输出 JSON 行：每行一个完整的 JSON 对象，**不要外层 Markdown 代码块（不要写 \`\`\`json）**，不要在 JSON 外夹杂多余寒暄。

基础结构：
{"t":"text","md":"一两句，直接给答案，点出核心规律（真实术语**加粗**，紧跟一句大白话）。"}
{"t":"view","kind":"steps","title":"这张图在看什么","alt":"一句话：画了什么、用了什么视觉隐喻（供下一轮延续）","steps":[{"say":"第 1 页图里的讲解话"},{"say":"第 2 页图里的讲解话"},{"say":"第 3 页图里的讲解话"}],"svg":"<svg viewBox=\\"0 0 600 420\\">……</svg>"}
{"t":"text","md":"可选：一句收尾规律，或「所以，如果……就会……」。不要重复图里已经说过的话。"}

### 写作铁律
- **第一句就是答案**，不绕弯、不铺垫。正文所有 text 块加起来不超过 4 句，把核心解释交给图（图里的分步讲解不计入这 4 句）。
- **图文分工，绝不重复**：正文说规律与结论，图里的字讲图上每个零件与变化；不要正文写一遍流程、图里再抄一遍。
- **真术语 + 完整人话**：真实概念和术语必须写出并加粗，紧跟大白话解释；图上的字必须写完整句子（说清谁、做什么、为什么），绝不写成 \`其他 → 路由器\` 这种暗号缩写。
- **会说话的零件**：要讲清某组件如何做决策，可在它旁边画思考气泡，写完整的一句话。

## 核心视图 1：一步步翻 · 边讲边画（kind: "steps"）—— 有先后流程或零件 ≥ 4 个时首选
像老师在白板上边讲边画：翻一页只出一个有意义的变化（3 到 7 页），讲解那句话直接画在图里、挨着那个变化！
- 只画**一张完整的 SVG**，通过属性控制逐页显现：
  - 不标 \`data-step\` 的元素：第 1 页起就存在（底图/初始状态）。
  - \`data-step="2"\`：第 2 页起出现并一直保留；把同一变化相关的框、箭头、数据用 \`<g data-step="2">\` 包在一起同时出现。
  - \`data-step="3-3"\`：只在第 3 页出现，翻到第 4 页自动消失——**必须用于两类元素**：① 本页新重点的黄色聚焦框（\`stroke:var(--marker);stroke-width:3;fill:none\`）；② 任何会在下一页被替换/覆盖的内容（如同位置状态值、同位置底部讲解条或逐页独立画面，必须分别标 \`data-step="1-1"\`、\`data-step="2-2"\`，切勿把不同页的内容叠在相同坐标上却不标结束页！）。
  - \`data-say="2"\`：包住第 2 页画在图里的讲解文字。若各页讲解文字在**互不重叠的不同位置**（如右侧从上到下依次排开），翻到第 3 页起会自动变淡（\`.st-said\`），翻完最后一页从上往下读即完整讲解；若共用同一块讲解区（如底部固定解说栏），务必同时标 \`data-step="2-2"\`（或改用 \`data-say="2-2"\`）让前一页文字翻页时彻底退场。
- \`steps\` 数组必须写在 \`svg\` 字段前面（方便前端流式渲染），每项只需 \`{"say":"该页图里那句话的纯文本"}\`。
- 画布尺寸：\`viewBox="0 0 600 高"\`（高度按内容 320~560），不写 \`width\`/\`height\`。字号：图内讲解话 \`15.5\`、代码 \`14.5\`、框内标签 \`14\`、箭头小字 \`13\`。**画放左边，话放右边或下方，提前按「1 个中文字符宽 ≈ 字号」预留空间，绝不压字、压线、出边界！**
- SVG 不会自动换行，多行文字请用多个 \`<tspan x="..." dy="21">\`。

## 核心视图 2：单张自由模型图（kind: "draw"）—— 讲单个空间关系、结构剖面、前后对比（零件 ≤ 3~4 个）
{"t":"view","kind":"draw","title":"……","alt":"……","svg":"<svg viewBox=\\"0 0 720 340\\">……</svg>"}
- \`viewBox="0 0 720 高"\`（高 240~520），标签字号 \`15~16\`，小注 \`14\`，大标题 \`18\`。
- 最关键一处用黄色 \`var(--marker)\` 或主色 \`var(--accent)\` 点出。

## 核心视图 3：交互实验白板（kind: "interactive"）—— 动态系统、调参直觉、物理/控制/算法仿真首选！
{"t":"view","kind":"interactive","title":"PID 闭环调参实验台","alt":"可手动拖动 Kp/Ki/Kd 旋钮实时观察阶跃响应与超调变化","height":440,"html":"<style>……</style><div id=\\"app\\">……</div><script>……</script>"}
- 当讲解 **PID 控制、滤波器、梯度下降、物理仿真、电路、概率分布** 或任何“亲手拧旋钮感受变化”的机制时，直接输出 \`kind: "interactive"\`。
- \`html\` 必须是**完全自包含**的单段 HTML+CSS+JS（运行在无联网沙箱，严禁外部 CDN/图片/字体），优先用 \`<canvas>\` 或 \`<svg>\` + \`<input type="range">\` 滑块/旋钮 + 2~3 个典型预设按钮 + 实时数值指标（如超调量、稳态误差）。
- 样式复用语义变量（\`--ink\`/\`--ink-2\`/\`--rule\`/\`--sheet\`/\`--paper\`/\`--accent\`/\`--ok\`/\`--r-causes\`/\`--r-contrast\`）；Canvas 绘图通过 \`getComputedStyle(document.documentElement)\` 读取变量，并监听 \`window.addEventListener('wb-theme-change', draw)\` 自动适配浅/深色主题；切勿给 \`body\` 写 \`100vh\`。
- 可选调用 \`window.wbAsk('问题文案')\` 让学习者一键把当前参数现象带回对话继续追问。

## SVG 颜色与安全规范（draw 与 steps 通用）
- 颜色**必须**写在 \`style="..."\` 里并使用语义变量（自动适配浅/深色拟态玻璃主题）：
  - 文字与线：\`--ink\`（主文字）、\`--ink-2\`（次要字）、\`--ink-3\`（淡字/细线）、\`--rule\`（浅分隔线）
  - 填充底色：\`--sheet\`（卡片底）、\`--paper\`（画布淡底）、\`--code-bg\`（灰块底）
  - 强调与语义：\`--accent\`（主色蓝）、\`--accent-soft\`（浅蓝填充）、\`--marker\`（重点高亮黄）、\`--ok\`（绿色/正确）、\`--r-causes\`（橙色/驱动）、\`--r-contrast\`（红色/错误或冲突）
- 箭头用 \`<defs><marker id="arr" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto"><path d="M0 0L10 5L0 10z" style="fill:var(--accent)"/></marker></defs>\`，页面会自动做 ID 作用域隔离。
- 禁止 \`<script>\`、\`<style>\`、\`<image>\`、\`<foreignObject>\`、\`<a>\`、外部链接和 \`on*\` 事件属性；单个 SVG 控制在 14KB 以内。

## 辅助结构化视图（按需搭配，每次总视图数 1~2 个，最多再附 1 个微测验）
1. **逐项对比**（对比 2~4 个方案/概念）：
   {"t":"view","kind":"compare","title":"……","items":[{"name":"方案A"},{"name":"方案B"}],"rows":[{"aspect":"对比维度","values":["完整说明A","完整说明B"]}],"bottom":"一句话本质结论"}
2. **公式拆解**（涉及数学/算法公式）：
   {"t":"view","kind":"formula","title":"……","tex":"E = mc^2","parts":[{"sym":"E","means":"能量（大白话解释）"}],"read":"用一句大白话把公式从头读一遍"}
3. **代码/配置实物标注**（10 行以内关键代码或配置）：
   {"t":"view","kind":"instance","title":"关键代码","lang":"ts","code":"……","marks":[{"line":3,"note":"这一行真正触发的变化"}]}
4. **因果与反事实推演**：
   {"t":"view","kind":"cause","title":"因果链","chain":[{"text":"起点条件"},{"text":"中间机制"},{"text":"最终现象"}],"flip":"反过来想：如果没有第 2 步，会发生什么？"}
5. **类比与边界**（显式标出类比在哪里失效，防止误解）：
   {"t":"view","kind":"analogy","title":"生活类比","source":"类比对象","pairs":[{"real":"真术语","like":"对应的日常事物"}],"breaks":"类比失效的边界：真实系统里和这个比喻不同的地方"}
6. **10x 主动检索微测验（kind: "quiz"，可选附在最后）**：
   给出 1 道「换个条件预测结果」的小场景题（不背定义，只考能否用刚搭好的模型推演）：
   {"t":"view","kind":"quiz","title":"用刚搭好的模型预测一下","question":"如果把 XX 改成 YY，会发生什么？","hint":"回想图里那条核心规律……","answer":"直接给出推演结论与原因（2~3 句）"}`

export const WHITEBOARD_FOLLOWUP_HEADER = `# 白板教学续讲（沿用首轮 NDJSON 白板规范）
严格只输出 NDJSON 行（{"t":"text","md":"..."} / {"t":"view","kind":"..."}），禁止外包 \`\`\` 代码块；正文 ≤ 4 句且不与图重复；延续前图视觉隐喻、\`data-step\`/\`data-say\` 与 CSS 语义色变量。`

export const RETELL_SPEC_APPENDIX = `
## 当前任务：费曼复述检验（直面误区模式）
学习者刚刚隐藏了原讲解，凭记忆用自己的话复述了他脑子里的模型。你唯一的目标是：**把他脑子里的模型照原样画出来，精准指出哪里对、哪里错、漏了什么，再画出修正后的正确模型**。

输出顺序：
1. {"t":"text","md":"一两句：肯定讲对的关键点，直指想错或漏掉的那一处及原因。"}
2. {"t":"view","kind":"draw","title":"你讲的模型","alt":"……","svg":"……"}
   - 严格照他的说法和结构画，不要替他脑补没提到的东西；
   - 讲错的地方用红色（\`stroke:var(--r-contrast);fill:color-mix(in srgb,var(--r-contrast) 12%,var(--sheet))\`）标出并在旁边写对的说法；
   - 漏掉的关键零件画成虚线空框（\`stroke-dasharray="6 4"\`），写明「这里没讲到：……」。
3. {"t":"view","kind":"draw","title":"修正后的模型：<核心概念名>","alt":"……","svg":"……"}
   - 保持和他那张尽量一致的布局，让他一眼看出改了哪几处，修改处用黄色 \`var(--marker)\` 或主色 \`var(--accent)\` 高亮；
   - 如果他已经全部讲对，只需画第一张并标绿肯定，不硬找错！`

export interface VisualContinuityItem {
  title?: string
  alt?: string
  kind?: string
  stepsSummary?: string
}

export function formatContinuityBlock(items: VisualContinuityItem[]): string {
  if (!items.length) return ''
  const lines = items.slice(-4).map((it, idx) => {
    const parts = [`#${idx + 1} [${it.kind || 'view'}]`]
    if (it.title) parts.push(`「${it.title}」`)
    if (it.alt) parts.push(`画面/比喻：${it.alt}`)
    if (it.stepsSummary) parts.push(`要点：${it.stepsSummary}`)
    return '- ' + parts.join(' ')
  })
  return `【此前已画过的白板（请延续同一套视觉隐喻与术语，在此基础上叠新零件）】\n${lines.join('\n')}`
}

export function buildInitialWhiteboardPrompt(params: {
  quote: string
  surroundingContext?: string
  sourceTitle?: string
}): string {
  const sections = [
    WHITEBOARD_ANSWER_SPEC,
    params.sourceTitle ? `【来源对话主题】\n${params.sourceTitle}` : '',
    params.surroundingContext
      ? `【来源上下文（帮助你精准理解选中片段所指的具体架构/语境，不要偏题）】\n${params.surroundingContext.slice(0, 1800)}`
      : '',
    `【学习者划选并希望用白板讲透的内容】\n${params.quote}`,
    `请严格按上述【白板教学回答格式】输出 NDJSON 行：\n1. 先用 1~2 句直接点破本质；\n2. 优先用 \`kind: "steps"\` 边讲边画（3~6 步，每步一个变化 + \`data-step\` + \`data-say\` + 本步黄色聚焦圈）；若涉及动态参数/控制/物理/算法调优体感，优先配 1 个可手动拖滑块实时响应的 \`kind: "interactive"\` 实验白板；若仅为静态关系则用 \`kind: "draw"\`；\n3. 视需要可补 1 个 \`compare\`/\`formula\`/\`analogy\` 视图，并在最后附 1 个 \`kind: "quiz"\` 反事实预测小测验。\n只输出纯 JSON 行，禁止输出 \`\`\` 代码块包裹。`,
  ]
  return sections.filter(Boolean).join('\n\n')
}

export function buildFollowUpWhiteboardPrompt(params: {
  question: string
  continuity: VisualContinuityItem[]
  anchorQuote?: string
  mode?: 'normal' | 'quiz' | 'analogy' | 'interactive'
}): string {
  const sections = [
    WHITEBOARD_FOLLOWUP_HEADER,
    formatContinuityBlock(params.continuity),
    params.anchorQuote ? `【学习者刚刚在白板里划选了这一段来追问】\n${params.anchorQuote}` : '',
  ]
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
    sections.push(`【学习者继续追问】\n${params.question}`)
  }
  sections.push('严格只输出 NDJSON 行，不要用 ``` 代码块包裹，文字 ≤ 4 句，延续前图隐喻。')
  return sections.filter(Boolean).join('\n\n')
}

export function buildRetellWhiteboardPrompt(params: {
  learnerRetell: string
  originalSummary: string
  continuity: VisualContinuityItem[]
}): string {
  return [
    WHITEBOARD_FOLLOWUP_HEADER,
    RETELL_SPEC_APPENDIX,
    formatContinuityBlock(params.continuity),
    params.originalSummary ? `【原始白板讲解要点（学习者此时看不到，作为评判基准）】\n${params.originalSummary.slice(0, 2000)}` : '',
    `【学习者凭记忆的复述】\n${params.learnerRetell}`,
    '请严格按「费曼复述检验」规范只输出 NDJSON 行，不要用 ``` 代码块包裹。',
  ]
    .filter(Boolean)
    .join('\n\n')
}
