// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import {
  applySvgStepState,
  evalStepElementState,
  parseStepRule,
  stampSvgStepClasses,
  type SvgRect,
} from './whiteboardSteps'

/**
 * Helper that builds a mock bounding-box reader from explicit SVG element attributes
 * (`x`, `y`, `width`, `height`, or `data-rect="x,y,w,h"`) so geometric overlap resolution
 * can be unit-tested deterministically under jsdom (which has no SVG layout engine).
 */
function makeAttrRectReader(overrides?: Map<string, SvgRect>) {
  return (el: Element): SvgRect | null => {
    const id = el.getAttribute('id')
    if (id && overrides?.has(id)) return overrides.get(id)!

    const dr = el.getAttribute('data-rect')
    if (dr) {
      const [x, y, w, h] = dr.split(',').map(Number)
      if ([x, y, w, h].every(Number.isFinite) && w > 0 && h > 0) return { x, y, w, h }
    }

    const tag = el.tagName.toLowerCase()
    if (tag === 'rect') {
      const x = Number(el.getAttribute('x') || 0)
      const y = Number(el.getAttribute('y') || 0)
      const w = Number(el.getAttribute('width') || 0)
      const h = Number(el.getAttribute('height') || 0)
      if (w > 0 && h > 0) return { x, y, w, h }
    }
    if (tag === 'text') {
      const x = Number(el.getAttribute('x') || 0)
      const y = Number(el.getAttribute('y') || 0)
      const text = (el.textContent || '').trim()
      if (!text) return null
      const w = Math.max(40, text.length * 14)
      const h = 20
      return { x, y: y - 16, w, h }
    }
    return null
  }
}

function mountStage(svgHtml: string): HTMLDivElement {
  const host = document.createElement('div')
  host.className = 'wb-stage'
  host.innerHTML = svgHtml
  return host
}

describe('Unified Whiteboard SVG Step & Overlap Engine', () => {
  it('parses standard, unicode-dash, range, plus, and comma-list step expressions', () => {
    expect(parseStepRule('2')).toEqual({
      segments: [{ from: 2, to: Infinity }],
      bounded: false,
      minFrom: 2,
    })
    expect(parseStepRule('2-2')).toEqual({
      segments: [{ from: 2, to: 2 }],
      bounded: true,
      minFrom: 2,
    })
    expect(parseStepRule('2–3')).toEqual({
      segments: [{ from: 2, to: 3 }],
      bounded: true,
      minFrom: 2,
    })
    expect(parseStepRule('1~2')).toEqual({
      segments: [{ from: 1, to: 2 }],
      bounded: true,
      minFrom: 1,
    })
    expect(parseStepRule('1, 3-4')).toEqual({
      segments: [
        { from: 1, to: 1 },
        { from: 3, to: 4 },
      ],
      bounded: true,
      minFrom: 1,
    })
    expect(parseStepRule('2+')).toEqual({
      segments: [{ from: 2, to: Infinity }],
      bounded: false,
      minFrom: 2,
    })
  })

  it('never lets data-say un-hide an element whose data-step range has ended', () => {
    // Regression test for combined data-step="1-1" + data-say="1"
    expect(evalStepElementState('1-1', '1', 1)).toMatchObject({ off: false, said: false })
    expect(evalStepElementState('1-1', '1', 2)).toMatchObject({ off: true, said: false })

    // Bounded data-say="1-1" also hides on step 2 instead of parseInt("1-1") === 1
    expect(evalStepElementState(null, '1-1', 1)).toMatchObject({ off: false, said: false })
    expect(evalStepElementState(null, '1-1', 2)).toMatchObject({ off: true, said: false })

    const svg =
      '<svg viewBox="0 0 600 400">' +
      '<g id="c1" data-step="1-1" data-say="1"><text x="20" y="360">第1页说明</text></g>' +
      '<g id="c2" data-step="2-2" data-say="2"><text x="20" y="360">第2页说明</text></g>' +
      '</svg>'
    const stage = mountStage(stampSvgStepClasses(svg, 1))

    applySvgStepState(stage, 1, { readRect: makeAttrRectReader() })
    expect(stage.querySelector('#c1')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#c2')?.classList.contains('st-off')).toBe(true)

    applySvgStepState(stage, 2, { readRect: makeAttrRectReader() })
    expect(stage.querySelector('#c1')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#c1')?.classList.contains('st-said')).toBe(false)
    expect(stage.querySelector('#c2')?.classList.contains('st-off')).toBe(false)
  })

  it('hides earlier overlapping data-say captions in a shared caption slot while keeping non-overlapping sidebar captions dimmed', () => {
    const sharedSlotSvg =
      '<svg viewBox="0 0 600 400">' +
      '<g id="s1" data-say="1"><text x="24" y="360">第1步：请求到达网关</text></g>' +
      '<g id="s2" data-say="2"><text x="24" y="360">第2步：鉴权校验通过</text></g>' +
      '<g id="s3" data-say="3"><text x="24" y="360">第3步：写入状态返回</text></g>' +
      '</svg>'
    const sharedStage = mountStage(sharedSlotSvg)
    const reader = makeAttrRectReader()

    // Step 1 -> only s1
    applySvgStepState(sharedStage, 1, { readRect: reader })
    expect(sharedStage.querySelector('#s1')?.classList.contains('st-off')).toBe(false)
    expect(sharedStage.querySelector('#s2')?.classList.contains('st-off')).toBe(true)
    expect(sharedStage.querySelector('#s3')?.classList.contains('st-off')).toBe(true)

    // Step 2 -> s1 is hidden (NOT dimmed behind s2!), only s2 is visible
    applySvgStepState(sharedStage, 2, { readRect: reader })
    expect(sharedStage.querySelector('#s1')?.classList.contains('st-off')).toBe(true)
    expect(sharedStage.querySelector('#s1')?.classList.contains('st-said')).toBe(false)
    expect(sharedStage.querySelector('#s2')?.classList.contains('st-off')).toBe(false)
    expect(sharedStage.querySelector('#s3')?.classList.contains('st-off')).toBe(true)

    // Step 3 -> s1 & s2 hidden, only s3 visible
    applySvgStepState(sharedStage, 3, { readRect: reader })
    expect(sharedStage.querySelector('#s1')?.classList.contains('st-off')).toBe(true)
    expect(sharedStage.querySelector('#s2')?.classList.contains('st-off')).toBe(true)
    expect(sharedStage.querySelector('#s3')?.classList.contains('st-off')).toBe(false)

    // Replay back to Step 1 -> s1 cleanly restored!
    applySvgStepState(sharedStage, 1, { readRect: reader })
    expect(sharedStage.querySelector('#s1')?.classList.contains('st-off')).toBe(false)
    expect(sharedStage.querySelector('#s2')?.classList.contains('st-off')).toBe(true)

    // Non-overlapping vertical sidebar captions stay dimmed (.st-said) as designed
    const stackedSvg =
      '<svg viewBox="0 0 600 400">' +
      '<g id="n1" data-say="1"><text x="340" y="60">第1步说明</text></g>' +
      '<g id="n2" data-say="2"><text x="340" y="160">第2步说明</text></g>' +
      '<g id="n3" data-say="3"><text x="340" y="260">第3步说明</text></g>' +
      '</svg>'
    const stackedStage = mountStage(stackedSvg)
    applySvgStepState(stackedStage, 2, { readRect: reader })
    expect(stackedStage.querySelector('#n1')?.classList.contains('st-off')).toBe(false)
    expect(stackedStage.querySelector('#n1')?.classList.contains('st-said')).toBe(true)
    expect(stackedStage.querySelector('#n2')?.classList.contains('st-off')).toBe(false)
    expect(stackedStage.querySelector('#n2')?.classList.contains('st-said')).toBe(false)
  })

  it('hides superseded full-page slide groups (<g data-step="1">, <g data-step="2">) instead of stacking them', () => {
    const slideSvg =
      '<svg viewBox="0 0 600 360">' +
      '<g id="p1" data-step="1">' +
      '  <rect x="20" y="20" width="560" height="280" style="fill:var(--sheet);stroke:var(--rule)"/>' +
      '  <text x="40" y="70">第一页：旧架构直连数据库</text>' +
      '</g>' +
      '<g id="p2" data-step="2">' +
      '  <rect x="20" y="20" width="560" height="280" style="fill:var(--sheet);stroke:var(--accent)"/>' +
      '  <text x="40" y="70">第二页：引入缓存层拦截读请求</text>' +
      '</g>' +
      '<g id="p3" data-step="3">' +
      '  <rect x="20" y="20" width="560" height="280" style="fill:var(--sheet);stroke:var(--ok)"/>' +
      '  <text x="40" y="70">第三页：异步刷盘与最终一致</text>' +
      '</g>' +
      '</svg>'

    const stage = mountStage(slideSvg)
    const reader = makeAttrRectReader()

    applySvgStepState(stage, 1, { readRect: reader })
    expect(stage.querySelector('#p1')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#p2')?.classList.contains('st-off')).toBe(true)

    applySvgStepState(stage, 2, { readRect: reader })
    expect(stage.querySelector('#p1')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#p2')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#p3')?.classList.contains('st-off')).toBe(true)

    applySvgStepState(stage, 3, { readRect: reader })
    expect(stage.querySelector('#p1')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#p2')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#p3')?.classList.contains('st-off')).toBe(false)

    // Back to Step 1
    applySvgStepState(stage, 1, { readRect: reader })
    expect(stage.querySelector('#p1')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#p2')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#p3')?.classList.contains('st-off')).toBe(true)
  })

  it('preserves cumulative diagrams, outer containers, inner panels, and stroke-only/translucent focus rings', () => {
    const cumulativeSvg =
      '<svg viewBox="0 0 600 400">' +
      // Outer architectural container introduced on step 1 with header text
      '<g id="outer" data-step="1">' +
      '  <rect x="20" y="20" width="560" height="340" style="fill:var(--paper);stroke:var(--rule)"/>' +
      '  <text x="40" y="48">系统边界</text>' +
      '</g>' +
      // Node 1 on step 1
      '<g id="node1" data-step="1">' +
      '  <rect x="40" y="80" width="140" height="60" style="fill:var(--sheet);stroke:var(--accent)"/>' +
      '  <text x="60" y="115">客户端</text>' +
      '</g>' +
      // Step 2 adds inner panel + node 2 in empty space + yellow focus ring over node 1 + translucent wash
      '<g id="node2" data-step="2">' +
      '  <rect x="240" y="80" width="140" height="60" style="fill:var(--sheet);stroke:var(--accent)"/>' +
      '  <text x="260" y="115">服务端</text>' +
      '</g>' +
      '<rect id="halo" data-step="2-2" x="36" y="76" width="148" height="68" style="fill:none;stroke:var(--marker);stroke-width:3"/>' +
      '<rect id="wash" data-step="2-2" x="40" y="80" width="140" height="60" style="fill:var(--marker);fill-opacity:0.2"/>' +
      // Step 3 adds large strictly inset sub-panel inside outer container without hitting header
      '<g id="subpanel" data-step="3">' +
      '  <rect x="40" y="160" width="520" height="180" style="fill:var(--sheet);stroke:var(--rule)"/>' +
      '  <text x="60" y="190">存储子系统</text>' +
      '</g>' +
      '</svg>'

    const stage = mountStage(cumulativeSvg)
    const reader = makeAttrRectReader()

    applySvgStepState(stage, 2, { readRect: reader })
    expect(stage.querySelector('#outer')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#node1')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#node2')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#halo')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#wash')?.classList.contains('st-off')).toBe(false)

    applySvgStepState(stage, 3, { readRect: reader })
    expect(stage.querySelector('#outer')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#node1')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#node2')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#subpanel')?.classList.contains('st-off')).toBe(false)
    // Transient step 2-2 halos disappear cleanly on step 3
    expect(stage.querySelector('#halo')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#wash')?.classList.contains('st-off')).toBe(true)
  })

  it('hides unmarked base text when overwritten in-place by a later step and restores it on step 1', () => {
    const overwriteSvg =
      '<svg viewBox="0 0 600 300">' +
      '<rect id="frame" x="40" y="40" width="200" height="80" style="fill:var(--sheet);stroke:var(--rule)"/>' +
      '<text id="baseVal" x="80" y="88">状态：待机</text>' +
      '<text id="step2Val" data-step="2" x="80" y="88">状态：运行中</text>' +
      '</svg>'

    const stage = mountStage(overwriteSvg)
    const reader = makeAttrRectReader()

    applySvgStepState(stage, 1, { readRect: reader })
    expect(stage.querySelector('#baseVal')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#step2Val')?.classList.contains('st-off')).toBe(true)

    applySvgStepState(stage, 2, { readRect: reader })
    expect(stage.querySelector('#frame')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#baseVal')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#step2Val')?.classList.contains('st-off')).toBe(false)

    // Back to Step 1 -> baseVal cleanly restored
    applySvgStepState(stage, 1, { readRect: reader })
    expect(stage.querySelector('#baseVal')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#step2Val')?.classList.contains('st-off')).toBe(true)
  })

  it('resolves nested data-say collisions without hiding non-overlapping parent data-step boxes', () => {
    const nestedSvg =
      '<svg viewBox="0 0 600 400">' +
      '<g id="g1" data-step="1">' +
      '  <rect x="20" y="40" width="160" height="80" style="fill:var(--sheet);stroke:var(--accent)"/>' +
      '  <text x="40" y="85">模块 A</text>' +
      '  <g id="say1" data-say="1"><text x="20" y="360">第1步：进入模块 A</text></g>' +
      '</g>' +
      '<g id="g2" data-step="2">' +
      '  <rect x="240" y="40" width="160" height="80" style="fill:var(--sheet);stroke:var(--ok)"/>' +
      '  <text x="260" y="85">模块 B</text>' +
      '  <g id="say2" data-say="2"><text x="20" y="360">第2步：流向模块 B</text></g>' +
      '</g>' +
      '</svg>'

    const stage = mountStage(nestedSvg)
    const reader = makeAttrRectReader()

    applySvgStepState(stage, 2, { readRect: reader })
    // Shared bottom caption say1 hides, say2 shows
    expect(stage.querySelector('#say1')?.classList.contains('st-off')).toBe(true)
    expect(stage.querySelector('#say2')?.classList.contains('st-off')).toBe(false)
    // Both non-overlapping diagram boxes g1 & g2 stay visible!
    expect(stage.querySelector('#g1')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('#g2')?.classList.contains('st-off')).toBe(false)
  })
})
