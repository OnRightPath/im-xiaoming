import { beforeAll, describe, expect, it } from 'vitest'
import { setLocale } from '@/i18n'
import {
  ensureKatexLoaded,
  hasMathDelimiters,
  parseFileRef,
  renderMarkdown,
  renderMathText,
  renderStreamingMarkdownBlocks,
  renderTexBlock,
  splitStreamingMarkdownBlocks,
} from './markdown'

beforeAll(async () => {
  await ensureKatexLoaded()
})

describe('markdown file reference links', () => {
  it('renders fenced code with standard Markdown pre/code elements', () => {
    const html = renderMarkdown('```ts\nconst value = 1\n```')
    expect(html).toContain('<pre><code class="language-ts">const value = 1\n</code></pre>')
    expect(html).not.toContain('code-card')
  })

  it('parses file:// links with line ranges and preserves data attributes', () => {
    const html = renderMarkdown('请看 [control.go](file:///home/alice/projects/im-xiaoming/internal/store/control.go#L406-L436)')
    expect(html).toContain('class="file-ref-link"')
    expect(html).toContain('data-file-path="/home/alice/projects/im-xiaoming/internal/store/control.go"')
    expect(html).toContain('data-file-line="406"')
  })

  it('parses relative links and inline code file paths without matching slash commands or MIME types', () => {
    const html = renderMarkdown('修改 `web/src/thread/ComposerBar.vue:42` 并避免 `/help` 与 `application/json`')
    expect(html).toContain('class="file-ref-code"')
    expect(html).toContain('data-file-path="web/src/thread/ComposerBar.vue"')
    expect(html).toContain('data-file-line="42"')
    expect(parseFileRef('/help', true)).toBeNull()
    expect(parseFileRef('application/json', true)).toBeNull()
  })

  it('opens external https links in a new tab and blocks javascript: links', () => {
    const html = renderMarkdown('[Site](https://llmapiprices.xyz) [Bad](javascript:alert(1))')
    expect(html).toContain('href="https://llmapiprices.xyz"')
    expect(html).toContain('target="_blank"')
    expect(html).not.toContain('javascript:')
  })

  it('caches repeated renders and splits long streaming blocks safely without breaking code fences or lists', () => {
    const mathHtml1 = renderMarkdown('公式 $E=mc^2$ 成立')
    const mathHtml2 = renderMarkdown('公式 $E=mc^2$ 成立')
    expect(mathHtml1).toBe(mathHtml2)
    expect(mathHtml1).toContain('katex')

    const filler = '这是一段用于测试长流式分段缓存的完整段落文本。'.repeat(32)
    const longStream = [
      filler,
      '```ts\nconst a = 1\n\nconst b = 2\n```',
      '- item 1\n\n- item 2',
      '结尾的新流式段落',
    ].join('\n\n')

    const blocks = splitStreamingMarkdownBlocks(longStream)
    expect(blocks.length).toBeGreaterThanOrEqual(3)
    expect(blocks.some((b) => b.includes('const a = 1') && b.includes('const b = 2'))).toBe(true)
    expect(blocks.some((b) => b.includes('- item 1') && b.includes('- item 2'))).toBe(true)
    expect(blocks[blocks.length - 1]).toBe('结尾的新流式段落')

    const rendered = renderStreamingMarkdownBlocks(longStream)
    expect(rendered).toHaveLength(blocks.length)
    expect(rendered.join('')).toContain('const b = 2')
    expect(rendered.join('')).toContain('结尾的新流式段落')
  })

  it('renders TeX blocks via lazy KaTeX without leaking raw HTML', () => {
    const ok = renderTexBlock('a^2 + b^2 = c^2', true)
    expect(ok).toContain('katex')
    const safe = renderTexBlock('<img src=x onerror=alert(1)>', false)
    expect(safe).not.toContain('<img')
  })

  it('avoids false KaTeX triggers on currency/shell $ while rendering valid inline math and preserving ol start', () => {
    const currency = renderMarkdown('Budget is $5 to $10 and shell uses $HOME and $PATH.')
    expect(currency).not.toContain('katex')
    expect(currency).toContain('$5 to $10')

    const validMath = renderMarkdown('单变量 $x$ 与公式 $\\alpha + \\beta$ 正常渲染')
    expect(validMath).toContain('katex')

    const sections = Array.from(
      { length: 8 },
      (_, idx) =>
        `${idx + 1}. **第 ${idx + 1} 项优化**：避免在流式输出期间反复重解析历史已经稳定的 Markdown 段落与列表。\n\n- 子项 ${idx + 1}.1：保留完整结构与缩进语义\n- 子项 ${idx + 1}.2：命中 LRU 缓存降低主线程阻塞\n\n> 总结 ${idx + 1}：稳定分段后每个增量只解析尾部块。`,
    ).join('\n\n')
    expect(sections.length).toBeGreaterThan(600)
    const blocks = splitStreamingMarkdownBlocks(sections)
    expect(blocks.length).toBeGreaterThanOrEqual(16)
    const rendered = renderStreamingMarkdownBlocks(sections, false, true)
    expect(rendered).toHaveLength(blocks.length)
    expect(rendered.some((html) => html.includes('<ol start="2">'))).toBe(true)
  })

  it('strips document-wide styles and forms while preserving inline math layout', () => {
    const html = renderMarkdown('Hello <style>body { color: red }</style><form>text</form>\n\n$E=mc^2$')
    expect(html).not.toMatch(/<(style|form)\b/i)
    expect(html).toContain('katex')
  })

  it('renders LaTeX \\(...\\), \\[...\\], bare math environments, and GFM ```math blocks', () => {
    const inlineParen = renderMarkdown('质能方程 \\(E = mc^2\\) 与 \\(\\left(\\frac{a}{b}\\right)^2\\) 成立')
    expect(inlineParen).toContain('katex')
    expect(inlineParen).not.toContain('katex-error')

    const displayBracket = renderMarkdown('推导结果：\n\\[\n\\int_0^\\infty e^{-x^2}\\,dx = \\frac{\\sqrt{\\pi}}{2}\n\\]')
    expect(displayBracket).toContain('katex-display')
    expect(displayBracket).not.toContain('katex-error')

    const bareAlign = renderMarkdown('\\begin{align}\na &= b + c \\\\\nd &= e + f\n\\end{align}')
    expect(bareAlign).toContain('katex-display')
    expect(bareAlign).not.toContain('katex-error')

    const fencedMath = renderMarkdown('```math\n\\nabla \\cdot \\mathbf{E} = \\frac{\\rho}{\\varepsilon_0}\n```')
    expect(fencedMath).toContain('katex-display')
    expect(fencedMath).not.toContain('<pre><code')

    const fencedLatex = renderMarkdown('```latex\n\\frac{a}{b}\n```')
    expect(fencedLatex).toContain('<pre><code class="language-latex">')
    expect(fencedLatex).not.toContain('katex')
  })

  it('supports spaced inline math, blockquoted display math, CJK text, and mhchem while guarding false positives', () => {
    const spaced = renderMarkdown('在 $ E = mc^2 $ 和 $ \\alpha + \\beta $ 条件下')
    expect(spaced).toContain('katex')
    expect(spaced).not.toContain('katex-error')

    const currencySpaced = renderMarkdown('Between $ 5 and $ 10, or $ 5 - $ 10 per day, and refs \\[1\\], \\[!NOTE\\], \\[link](https://example.com).')
    expect(currencySpaced).not.toContain('katex')

    const quoted = renderMarkdown('> 公式如下：\n> $$\n> E = mc^2\n> $$\n>\n> \\[\n> a^2 + b^2 = c^2\n> \\]')
    expect(quoted).toContain('<blockquote>')
    expect(quoted).toContain('katex-display')
    expect(quoted).not.toContain('katex-error')

    const cjkAndChem = renderMarkdown('速度 $\\text{速度} = \\frac{\\text{距离}}{\\text{时间}}$ 与反应 $\\ce{2H2 + O2 -> 2H2O}$')
    expect(cjkAndChem).toContain('katex')
    expect(cjkAndChem).not.toContain('katex-error')
  })

  it('protects unclosed streaming fences, tilde fences, and multi-backtick inline code from math parsing', () => {
    const multiBacktick = renderMarkdown('用 ``$E=mc^2$`` 和 `\\(x+1\\)` 展示源码')
    expect(multiBacktick).not.toContain('katex')

    const tildeFence = renderMarkdown('~~~bash\nPRICE=$100\nTAX=$20\n~~~')
    expect(tildeFence).not.toContain('katex')

    const unclosedFence = renderMarkdown('```bash\necho $HOME and $PATH\n$x=1$')
    expect(unclosedFence).not.toContain('katex')
  })

  it('keeps multi-line \\[...\\], \\begin{align}, and trailing $$ blocks intact during streaming block splits', () => {
    const filler = '用于触发流式长文本分块的前置说明段落内容。'.repeat(24)
    const doc = [
      filler,
      '\\[\na = b\n\nc = d\n\\]',
      '\\begin{align}\nx &= 1 \\\\\n\ny &= 2\n\\end{align}',
      '公式：$$\np + q = r\n\ns = t $$',
      '结尾普通段落，含链接 \\[foo](https://example.com)',
      '最后一段',
    ].join('\n\n')
    const blocks = splitStreamingMarkdownBlocks(doc)
    expect(blocks.some((b) => b.includes('\\[') && b.includes('\\]') && b.includes('c = d'))).toBe(true)
    expect(blocks.some((b) => b.includes('\\begin{align}') && b.includes('\\end{align}'))).toBe(true)
    expect(blocks.some((b) => b.includes('p + q = r') && b.includes('s = t $$'))).toBe(true)
    expect(blocks[blocks.length - 1]).toBe('最后一段')
  })

  it('strips outer delimiters in renderTexBlock and renders safe math-only text via renderMathText', () => {
    const stripped = renderTexBlock('$$E = mc^2$$', true)
    expect(stripped).toContain('katex-display')
    expect(stripped).not.toContain('katex-error')

    const bracketStripped = renderTexBlock('\\[a^2 + b^2 = c^2\\]', true)
    expect(bracketStripped).toContain('katex-display')
    expect(bracketStripped).not.toContain('katex-error')

    expect(hasMathDelimiters('plain text without math')).toBe(false)
    expect(hasMathDelimiters('formula \\(x^2\\)')).toBe(true)

    const mathText = renderMathText('foo_bar <img src=x onerror=alert(1)> \\(x^2 + 1\\)')
    expect(mathText).toContain('foo_bar')
    expect(mathText).not.toContain('<em>')
    expect(mathText).not.toContain('<img')
    expect(mathText).toContain('katex')
  })

  it('localizes file-ref tooltips and isolates markdownCache across locale switches', () => {
    setLocale('zh-CN')
    const zh = renderMarkdown('查看 `src/main.ts:12`')
    expect(zh).toContain('title="打开 src/main.ts 第 12 行"')

    setLocale('en-US')
    const en = renderMarkdown('查看 `src/main.ts:12`')
    expect(en).toContain('title="Open src/main.ts line 12"')

    setLocale('zh-CN')
  })
})
