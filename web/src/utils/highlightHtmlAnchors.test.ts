// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import type { AnchorView } from '@/kernel/types'
import { highlightHtmlAnchors } from './highlightHtmlAnchors'

function makeAnchor(partial: Partial<AnchorView> & { id: string; quote: string }): AnchorView {
  return {
    artifactId: 'file:demo.md',
    kind: 'annotation',
    note: '',
    status: 'open',
    intent: 'edit',
    messages: [],
    updatedAt: '2026-01-01T00:00:00Z',
    ...partial,
  }
}

describe('highlightHtmlAnchors', () => {
  it('wraps matched text node without corrupting HTML attributes or tags', () => {
    const html = '<p class="lead"><a href="https://example.com/class" title="class title">The class keyword</a> explains href usage.</p>'
    const out = highlightHtmlAnchors(html, [
      makeAnchor({ id: 'a1', quote: 'class', note: 'rename term' }),
      makeAnchor({ id: 'a2', quote: 'href', note: 'clarify link', status: 'resolved' }),
    ])

    const container = document.createElement('div')
    container.innerHTML = out

    const p = container.querySelector('p')
    expect(p?.getAttribute('class')).toBe('lead')
    const a = container.querySelector('a')
    expect(a?.getAttribute('href')).toBe('https://example.com/class')
    expect(a?.getAttribute('title')).toBe('class title')

    const marks = container.querySelectorAll('mark.v4-mark')
    expect(marks).toHaveLength(2)
    expect(marks[0].getAttribute('data-anchor-id')).toBe('a1')
    expect(marks[0].classList.contains('open')).toBe(true)
    expect(marks[0].querySelector('sup')?.textContent).toBe('1')

    expect(marks[1].getAttribute('data-anchor-id')).toBe('a2')
    expect(marks[1].classList.contains('resolved')).toBe(true)
    expect(marks[1].querySelector('sup')?.textContent).toBe('✓2')
  })

  it('prevents XSS payloads in anchor note, id, or quote', () => {
    const html = '<p>Use &lt;script&gt;alert(1)&lt;/script&gt; safely.</p>'
    const out = highlightHtmlAnchors(html, [
      makeAnchor({
        id: '"><img src=x onerror=alert(1)>',
        quote: '<script>alert(1)</script>',
        note: '"><script>evil()</script>',
        intent: 'delete',
      }),
    ])

    const container = document.createElement('div')
    container.innerHTML = out
    expect(container.querySelector('script')).toBeNull()
    expect(container.querySelector('img')).toBeNull()
    const mark = container.querySelector('mark.v4-mark.delete')
    expect(mark).not.toBeNull()
    expect(mark?.firstChild?.textContent).toBe('<script>alert(1)</script>')
  })

  it('does not double-wrap already highlighted marks or selection-ignored badges', () => {
    const html = '<p>Hello world again</p>'
    const out = highlightHtmlAnchors(html, [
      makeAnchor({ id: 'a1', quote: 'Hello world' }),
      makeAnchor({ id: 'a2', quote: 'world' }),
    ])

    const container = document.createElement('div')
    container.innerHTML = out
    const marks = container.querySelectorAll('mark.v4-mark')
    expect(marks).toHaveLength(1)
    expect(marks[0].getAttribute('data-anchor-id')).toBe('a1')
  })

  it('never inserts highlight marks inside rendered KaTeX formulas', () => {
    const html =
      '<p>公式 <span class="katex"><span class="katex-mathml"><math><mi>E</mi></math></span><span class="katex-html"><span class="mord">alpha</span></span></span> 说明 alpha 变量。</p>'
    const out = highlightHtmlAnchors(html, [
      makeAnchor({ id: 'a1', quote: 'alpha', note: 'check' }),
    ])
    const container = document.createElement('div')
    container.innerHTML = out
    expect(container.querySelector('.katex mark')).toBeNull()
    const marks = container.querySelectorAll('mark.v4-mark')
    expect(marks).toHaveLength(1)
    expect(marks[0].firstChild?.textContent).toBe('alpha')
  })
})
