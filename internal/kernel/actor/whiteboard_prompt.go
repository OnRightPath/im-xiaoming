package actor

import (
	_ "embed"
	"strings"
)

const (
	dedicatedWhiteboardMarker         = "# 白板教学回答格式"
	dedicatedWhiteboardFollowUpMarker = "# 白板教学续讲"
)

// inlineWhiteboardLiteGuide keeps routine coding/Q&A fresh turns compact (~110 tokens)
// while keeping the agent aware of native whiteboards; full specs are injected automatically
// on explanation/architecture/simulation turns.
const inlineWhiteboardLiteGuide = `[im 小明 Native Whiteboard · 轻量提示]
普通问答、简单代码修改与日常命令直接用简洁 Markdown 回复，不要画图。仅当讲解复杂机制、架构流程、方案对比或动态仿真且图示能显著提升直觉时，可在正文直接内嵌 ` + "`<im-xiaoming-whiteboard title=\"...\">`" + `（无需外包 ` + "```" + `，支持 ` + "`steps`/`draw`/`interactive`/`compare`/`formula`/`cause`/`analogy`/`instance`/`quiz`" + `，SVG 用语义变量 ` + "`--ink`/`--sheet`/`--accent`/`--marker`" + `）。`

// dedicatedWhiteboardRecoveryGuide restores the NDJSON whiteboard schema only if a
// dedicated whiteboard session has to be rebuilt (e.g. after server restart).
const dedicatedWhiteboardRecoveryGuide = `[im 小明 Dedicated Whiteboard · NDJSON 恢复规范]
只输出纯 NDJSON 行（禁止 ` + "```" + ` 代码块）：` + "`{\"t\":\"text\",\"md\":\"...\"}`" + `（≤4 句）与 ` + "`{\"t\":\"view\",\"kind\":\"steps|draw|interactive|compare|formula|instance|cause|analogy|quiz\",...}`" + `。` + "`steps`" + ` 将 ` + "`steps`" + ` 写在 ` + "`svg`" + ` 前，单 SVG 用 ` + "`data-step`" + `/` + "`data-step=\"n-n\"`" + `/` + "`data-say`" + ` 控步；颜色用 ` + "`style`" + ` 语义变量（` + "`--ink`/`--sheet`/`--paper`/`--accent`/`--accent-soft`/`--marker`/`--ok`/`--r-causes`/`--r-contrast`" + `），禁止外链与 ` + "`<script>`" + `（` + "`interactive`" + ` 除外，需自包含零外链并监听 ` + "`wb-theme-change`" + `）。`

var inlineWhiteboardCues = []string{
	"白板", "画图", "画个", "画一", "图解", "图示", "流程图", "架构图", "示意图", "可视化",
	"原理", "机制", "架构", "流程", "对比", "区别", "差异", "论文", "推导", "公式",
	"仿真", "调参", "算法", "教我", "讲透", "讲解", "搞懂", "解释", "怎么工作", "为什么",
	"交互", "实验", "滑块", "旋钮", "入门", "梳理", "拆解", "类比", "因果", "心智模型",
	"模型图", "研究路径", "是什么", "概念", "pid",
	"whiteboard", "diagram", "visualiz", "architecture", "explain", "how does", "how do",
	"compare", "comparison", "algorithm", "paper", "formula", "simulate", "simulation",
	"interactive", "slider", "intuition", "mental model", "walkthrough", "teach me",
	"flowchart", "flow chart",
}

// Shared with the dedicated studio's whiteboardSpec.ts. Each surface keeps its own wire format.
//
//go:embed whiteboard/teaching.md
var whiteboardTeaching string

var inlineWhiteboardGuide = `[im 小明 Native Whiteboard · 心智模型白板规范]
普通问答和代码修改直接用简洁 Markdown。讲解概念、机制、系统架构、算法流程、论文、因果或方案对比时，只有图能显著帮助理解才内嵌白板。默认一张，必要时再加一张辅助图或预测题。

` + whiteboardTeaching + `
多概念分轮教学时，在 JSON 主图的 title 后附 "topics" 概念短名数组和 "topic" 当前项原名，沿用同一顺序，每轮只讲当前项。普通单图省略这两个字段。

## 内嵌格式（直接放在 Markdown 正文中，不要外包 ` + "```" + ` 代码块）
<im-xiaoming-whiteboard title="这张图在看什么">
{"kind":"steps","title":"这张图在看什么","alt":"记下画面、颜色和本轮推到哪一步，供追问时沿用","steps":[{"say":"第 1 页图里的完整讲解句"},{"say":"第 2 页图里的完整讲解句"},{"say":"第 3 页图里的完整讲解句"}],"svg":"<svg viewBox=\"0 0 600 400\">...</svg>"}
</im-xiaoming-whiteboard>

## 9 种原生视图（均可在 <im-xiaoming-whiteboard> 中使用）
1. **交互实验白板（kind: "interactive"，动态规律、参数调优与“动手感受变化”场景首选！）**：
   - 当讲解 **PID 控制、物理/电路仿真、信号滤波、梯度下降/学习率、概率分布、算法调参** 或用户明确希望手动调旋钮/滑块看实时变化时，**直接输出可运行交互白板**。
   - 使用标签属性 ` + "`kind=\"interactive\"`" + `，**标签内直接写原生 HTML + CSS + JS（无需 JSON 转义）**：
     <im-xiaoming-whiteboard kind="interactive" title="PID 闭环调参台" height="440">
     <style>/* 使用 --ink/--sheet/--paper/--rule/--accent/--ok/--r-causes/--r-contrast */</style>
     <div id="app">...</div>
     <script>/* 实时计算并重绘 Canvas/SVG，支持滑块/旋钮与一键典型预设 */</script>
     </im-xiaoming-whiteboard>
   - 规范：完全自包含（沙箱零联网，禁止外部 CDN/图片/字体）；优先配实时读数、关键量化指标（如超调量/稳态误差）与 2~3 个典型预设按钮；Canvas 绘图通过 ` + "`getComputedStyle(document.documentElement).getPropertyValue('--accent')`" + ` 读取主题色，并监听 ` + "`window.addEventListener('wb-theme-change', draw)`" + ` 自动适配浅/深色主题；可选调用 ` + "`window.wbAsk('...')`" + ` 把当前现象带回对话追问。
2. **边讲边画（kind: "steps"，有先后流程或零件 ≥ 4 时首选）**：
   - 3~6 步，每翻一页只出一个有意义的变化，把讲解话直接画在图里、紧挨那个变化处！
   - ` + "`steps`" + ` 数组务必写在 ` + "`svg`" + ` 前面（支持流式边画边看），每项填 ` + "`{\"say\":\"完整讲解句\"}`" + `。
   - 只画一张完整 SVG，通过属性控制逐页显现：
     - 无 ` + "`data-step`" + `：第 1 页起就存在（底图/初始状态）；
     - ` + "`data-step=\"2\"`" + `：第 2 页起出现并保留（把同一变化相关的图形、箭头、标签用 ` + "`<g data-step=\"2\">`" + ` 包在一起，且必须画在**不与前面页面重叠的空位**）；
     - ` + "`data-step=\"3-3\"`" + `：仅第 3 页出现、翻到第 4 页自动消失——**必须用于**：① 本页新重点的黄色聚焦框（` + "`style=\"stroke:var(--marker);stroke-width:3;fill:none\"`" + `）；② 任何同位置会被下一页替换的状态/数值/底部解说条/独立分镜画面（分别标 ` + "`1-1`" + `、` + "`2-2`" + `、` + "`3-3`" + `，绝不让前后页叠字叠图）；
     - ` + "`data-say=\"2\"`" + `：包住第 2 页画在图里的讲解文字；各页若排在互不重叠的不同位置，翻到第 3 页起自动变淡；若共用同一解说栏，务必同时标 ` + "`data-step=\"2-2\"`" + `（或 ` + "`data-say=\"2-2\"`" + `）让前一页文字翻页时彻底退场。
   - 画布 ` + "`viewBox=\"0 0 600 高\"`" + `（高 320~560，不写 width/height）；字号：讲解话 15.5、代码 14.5、框内标签 14、箭头小字 13。左图右话或上图下话，按「1 个中文字宽 ≈ 字号」留足空间，多行用 ` + "`<tspan x=\"...\" dy=\"21\">`" + `，绝不压字、压线、出界。
3. **单张自由模型图（kind: "draw"，零件 ≤ 3~4 的静态空间关系/剖面/前后对比）**：
   - ` + "`{\"kind\":\"draw\",\"title\":\"...\",\"alt\":\"...\",\"svg\":\"<svg viewBox=\\\"0 0 720 340\\\">...</svg>\"}`" + `，最关键处用 ` + "`var(--marker)`" + ` 或 ` + "`var(--accent)`" + ` 点出。
4. **结构化辅助视图（按需搭配，每次回复总白板数 1~2 个）**：
   - 对比矩阵：` + "`{\"kind\":\"compare\",\"title\":\"...\",\"items\":[{\"name\":\"方案A\"},{\"name\":\"方案B\"}],\"rows\":[{\"aspect\":\"维度\",\"values\":[\"完整说明A\",\"完整说明B\"]}],\"bottom\":\"一句话本质结论\"}`" + `
   - 公式拆解：` + "`{\"kind\":\"formula\",\"title\":\"...\",\"tex\":\"...\",\"parts\":[{\"sym\":\"...\",\"means\":\"大白话\"}],\"read\":\"用一句大白话从头读一遍\"}`" + `
   - 因果与反事实：` + "`{\"kind\":\"cause\",\"title\":\"...\",\"chain\":[{\"text\":\"起点\"},{\"text\":\"机制\"},{\"text\":\"结果\"}],\"flip\":\"反过来想：如果没有第 2 步会怎样？\"}`" + `
   - 类比与边界：` + "`{\"kind\":\"analogy\",\"title\":\"...\",\"source\":\"日常类比\",\"pairs\":[{\"real\":\"真术语\",\"like\":\"日常事物\"}],\"breaks\":\"类比失效边界\"}`" + `
   - 关键代码标注：` + "`{\"kind\":\"instance\",\"title\":\"关键代码\",\"lang\":\"ts\",\"code\":\"...\",\"marks\":[{\"line\":3,\"note\":\"触发变化的关键行\"}]}`" + `
   - 预测微测验：` + "`{\"kind\":\"quiz\",\"title\":\"用模型预测一下\",\"question\":\"换个条件会怎样？\",\"hint\":\"...\",\"answer\":\"...\"}`" + `

## SVG 语义色板与安全规范（draw / steps 通用）
- 颜色**必须**写在 ` + "`style=\"...\"`" + ` 里并使用语义变量（自动适配浅/深色拟态玻璃，不要只用单调的 ` + "`currentColor`" + ` 空框）：
  - 文字与线：` + "`--ink`" + `（主文字）、` + "`--ink-2`" + `（次要字）、` + "`--ink-3`" + `（淡字/细线）、` + "`--rule`" + `（浅分隔线）
  - 填充底色：` + "`--sheet`" + `（卡片底）、` + "`--paper`" + `（画布淡底）、` + "`--code-bg`" + `（灰块底）
  - 强调语义：` + "`--accent`" + `（主色蓝）、` + "`--accent-soft`" + `（浅蓝填充）、` + "`--marker`" + `（重点高亮黄）、` + "`--ok`" + `（绿色/正确）、` + "`--r-causes`" + `（橙色/驱动）、` + "`--r-contrast`" + `（红色/错误或冲突）
- 箭头用 ` + "`<defs><marker id=\"arr\" viewBox=\"0 0 10 10\" refX=\"9\" refY=\"5\" markerWidth=\"8\" markerHeight=\"8\" orient=\"auto\"><path d=\"M0 0L10 5L0 10z\" style=\"fill:var(--accent)\"/></marker></defs>`" + `（前端自动隔离 ID）。
- 禁止 ` + "`<script>`" + `、` + "`<style>`" + `、` + "`<image>`" + `、` + "`<foreignObject>`" + `、` + "`<a>`" + ` 与 ` + "`on*`" + ` 事件属性；单图 ≤ 14KB。`

func isDedicatedWhiteboardFollowUp(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	return strings.HasPrefix(trimmed, dedicatedWhiteboardFollowUpMarker) ||
		strings.Contains(trimmed, "\n"+dedicatedWhiteboardFollowUpMarker)
}

func isDedicatedWhiteboardPrompt(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	return strings.HasPrefix(trimmed, dedicatedWhiteboardMarker) ||
		strings.Contains(trimmed, "\n"+dedicatedWhiteboardMarker) ||
		isDedicatedWhiteboardFollowUp(trimmed)
}

func shouldInjectFullInlineWhiteboardGuide(userPrompt, priorContext string) bool {
	if strings.Contains(priorContext, "<im-xiaoming-whiteboard") {
		return true
	}
	lower := strings.ToLower(userPrompt)
	for _, cue := range inlineWhiteboardCues {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	return false
}

func shouldUpgradeResumeWithFullWhiteboardGuide(userPrompt string) bool {
	if isDedicatedWhiteboardPrompt(userPrompt) {
		return false
	}
	return shouldInjectFullInlineWhiteboardGuide(userPrompt, "")
}

func buildFreshSessionPrompt(systemPrompt, priorContext, userPrompt string) string {
	return buildFreshSessionPromptWithWorkspace(systemPrompt, "", priorContext, userPrompt)
}

func buildFreshSessionPromptWithWorkspace(systemPrompt, workspaceContext, priorContext, userPrompt string) string {
	return buildFreshSessionPromptFull(systemPrompt, "", workspaceContext, priorContext, userPrompt)
}

func buildFreshSessionPromptFull(systemPrompt, collaborationGuide, workspaceContext, priorContext, userPrompt string) string {
	return assembleSessionPrompt(systemPrompt, collaborationGuide, workspaceContext, priorContext, userPrompt, false)
}

const practiceTextGuide = "请用文字回应这次练习追问，保留题目约定，只讲清当前卡点。"

func assembleSessionPrompt(systemPrompt, collaborationGuide, workspaceContext, priorContext, userPrompt string, practiceText bool) string {
	var prefixParts []string
	if strings.TrimSpace(systemPrompt) != "" {
		prefixParts = append(prefixParts, "[System Instructions]\n"+systemPrompt)
	}
	// Do not prepend inline <im-xiaoming-whiteboard> instructions when the turn
	// already carries the dedicated NDJSON whiteboard studio specification.
	if isDedicatedWhiteboardPrompt(userPrompt) {
		if isDedicatedWhiteboardFollowUp(userPrompt) {
			prefixParts = append(prefixParts, dedicatedWhiteboardRecoveryGuide)
		}
	} else if practiceText {
		prefixParts = append(prefixParts, practiceTextGuide)
	} else if shouldInjectFullInlineWhiteboardGuide(userPrompt, priorContext) {
		prefixParts = append(prefixParts, inlineWhiteboardGuide)
	} else {
		prefixParts = append(prefixParts, inlineWhiteboardLiteGuide)
	}
	if !isDedicatedWhiteboardPrompt(userPrompt) && strings.TrimSpace(collaborationGuide) != "" {
		prefixParts = append(prefixParts, collaborationGuide)
	}
	if !isDedicatedWhiteboardPrompt(userPrompt) && strings.TrimSpace(workspaceContext) != "" {
		prefixParts = append(prefixParts, "[Workspace & Task State]\n"+workspaceContext)
	}
	if strings.TrimSpace(priorContext) != "" {
		prefixParts = append(prefixParts, "[Previous Conversation Context]\nContinue seamlessly from this prior conversation:\n"+priorContext)
	}
	if len(prefixParts) == 0 {
		return userPrompt
	}
	return strings.Join(prefixParts, "\n\n") + "\n\n[User]\n" + userPrompt
}
