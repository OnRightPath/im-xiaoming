// @vitest-environment jsdom
import { beforeAll, describe, expect, it } from 'vitest'
import { ensureKatexLoaded, renderMarkdown } from '@/kernel/markdown'

beforeAll(async () => {
  await ensureKatexLoaded()
})
import {
  extractCleanRangeText,
  extractCleanSelectionText,
  extractSurroundingContext,
} from './selectionText'

function selectAllIn(el: HTMLElement): Range {
  const range = document.createRange()
  range.selectNodeContents(el)
  return range
}

describe('clean DOM selection extraction for whiteboard', () => {
  it('restores clean inline LaTeX instead of duplicated KaTeX MathML+HTML line breaks', () => {
    const md = [
      '- **SmoothL1（平滑绝对误差）**：预测误差 $|e|<1$ 时按 $\\frac{1}{2}e^2$ 算，$|e|\\ge 1$ 时按 $|e|-0.5$ 算（对标准化后的连续变量，单格损失典型值约 $0.1\\sim 0.4$）。',
      '- **CrossEntropy（交叉熵）**：$-\\ln p_{\\text{真实类}}$（二分类瞎猜就是 $\\ln 2 \\approx 0.69$，五分类瞎猜是 $\\ln 5 \\approx 1.61$）。',
    ].join('\n')

    const container = document.createElement('div')
    container.className = 'prose'
    container.innerHTML = renderMarkdown(md)
    document.body.appendChild(container)

    try {
      const text = extractCleanRangeText(selectAllIn(container))
      expect(text).toBe(
        [
          'SmoothL1（平滑绝对误差）：预测误差 $|e|<1$ 时按 $\\frac{1}{2}e^2$ 算，$|e|\\ge 1$ 时按 $|e|-0.5$ 算（对标准化后的连续变量，单格损失典型值约 $0.1\\sim 0.4$）。',
          'CrossEntropy（交叉熵）：$-\\ln p_{\\text{真实类}}$（二分类瞎猜就是 $\\ln 2 \\approx 0.69$，五分类瞎猜是 $\\ln 5 \\approx 1.61$）。',
        ].join('\n'),
      )
      // Must never contain zero-width spaces, MathML invisible operators, or Math Italic Unicode.
      expect(text).not.toMatch(/[\u200B\u2061\uFEFF]/)
      expect(text).not.toContain('𝑒')
      expect(text).not.toContain('𝑝')
    } finally {
      container.remove()
    }
  })

  it('expands partial selections starting or ending inside a KaTeX formula without mutating the original range', () => {
    const md = '状态空间方程 $\\dot{x} = Ax + Bu,\\; y = Cx + Du$：把复杂系统拆成两层。'
    const container = document.createElement('div')
    container.className = 'prose'
    container.innerHTML = renderMarkdown(md)
    document.body.appendChild(container)

    try {
      const innerMathNode = container.querySelector('.katex-html .mord')
      expect(innerMathNode).toBeTruthy()
      const p = container.querySelector('p')!
      const range = document.createRange()
      range.setStart(innerMathNode!.firstChild || innerMathNode!, 0)
      range.setEnd(p, p.childNodes.length)

      const origStart = range.startContainer
      const text = extractCleanRangeText(range)
      expect(range.startContainer).toBe(origStart)
      expect(text).toBe('$\\dot{x} = Ax + Bu,\\; y = Cx + Du$：把复杂系统拆成两层。')
    } finally {
      container.remove()
    }
  })

  it('extracts display math blocks with $$ delimiters and keeps surrounding paragraphs separate', () => {
    const md = '定义能量函数：\n\n$$V(x) > 0, \\quad \\dot{V}(x) < 0$$\n\n系统必然稳定。'
    const container = document.createElement('div')
    container.className = 'prose'
    container.innerHTML = renderMarkdown(md)
    document.body.appendChild(container)

    try {
      const text = extractCleanRangeText(selectAllIn(container))
      expect(text).toBe('定义能量函数：\n$$V(x) > 0, \\quad \\dot{V}(x) < 0$$\n系统必然稳定。')
    } finally {
      container.remove()
    }
  })

  it('strips code-card headers and preserves code indentation/newlines alongside prose', () => {
    const md = '核心代码：\n\n```python\ndef step(x):\n    return x + 1\n```\n\n结束。'
    const container = document.createElement('div')
    container.className = 'prose'
    container.innerHTML = renderMarkdown(md)
    document.body.appendChild(container)

    try {
      const text = extractCleanRangeText(selectAllIn(container))
      expect(text).not.toContain('复制')
      expect(text).toContain('def step(x):\n    return x + 1')
      expect(text).toContain('核心代码：')
      expect(text).toContain('结束。')
    } finally {
      container.remove()
    }
  })

  it('formats Markdown tables as clean pipe-separated rows and skips hidden SVG steps', () => {
    const container = document.createElement('div')
    container.innerHTML = `
      <div class="prose">
        <table>
          <thead><tr><th>方案</th><th>代价</th></tr></thead>
          <tbody><tr><td>SmoothL1</td><td>$O(1)$</td></tr></tbody>
        </table>
      </div>
      <div class="wb-stage">
        <svg viewBox="0 0 200 100">
          <g><text>可见步骤</text></g>
          <g class="st-off"><text>隐藏未来步骤</text></g>
        </svg>
      </div>
    `
    document.body.appendChild(container)

    try {
      const text = extractCleanRangeText(selectAllIn(container))
      expect(text).toContain('方案 | 代价')
      expect(text).toContain('SmoothL1 | $O(1)$')
      expect(text).toContain('可见步骤')
      expect(text).not.toContain('隐藏未来步骤')
    } finally {
      container.remove()
    }
  })

  it('extracts selected text from active textarea when editing files', () => {
    const ta = document.createElement('textarea')
    ta.value = 'alpha beta gamma'
    document.body.appendChild(ta)
    ta.focus()
    ta.setSelectionRange(6, 10)
    try {
      expect(extractCleanSelectionText(window.getSelection())).toBe('beta')
    } finally {
      ta.remove()
    }
  })

  it('preserves underscores, asterisks, and backslash escapes inside LaTeX through marked rendering', () => {
    const md = '矩阵公式 $a_1 * b_2 + c_3$ 与 $$\\begin{pmatrix} a & b \\\\ c & d \\end{pmatrix}$$ 保持原样。'
    const container = document.createElement('div')
    container.className = 'prose'
    container.innerHTML = renderMarkdown(md)
    document.body.appendChild(container)

    try {
      expect(container.querySelector('em')).toBeNull()
      const text = extractCleanRangeText(selectAllIn(container))
      expect(text).toBe('矩阵公式 $a_1 * b_2 + c_3$ 与\n$$\\begin{pmatrix} a & b \\\\ c & d \\end{pmatrix}$$\n保持原样。')
    } finally {
      container.remove()
    }
  })

  it('extracts surrounding context centered near the selected quote in long turns', () => {
    const prefix = '前文铺垫内容。'.repeat(260) // ~1820 chars
    const target = '核心机制：SmoothL1 在误差大于 1 时切换为线性斜率。'
    const suffix = '后文补充说明。'.repeat(120)
    const full = `${prefix}\n\n${target}\n\n${suffix}`

    const ctx = extractSurroundingContext(full, 'SmoothL1 在误差大于 1 时切换为线性斜率', 1200)
    expect(ctx.length).toBeLessThanOrEqual(1200)
    expect(ctx).toContain(target)
  })
})
