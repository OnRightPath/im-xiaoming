// @vitest-environment jsdom
import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import WhiteboardCard from './WhiteboardCard.vue'
import type { WhiteboardData } from '@/kernel/whiteboard'

describe('WhiteboardCard step playback', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('shows the full explanation alongside short SVG labels and keeps it in sync in fullscreen', async () => {
    const first = '先把 −ln q 理解为“意外程度”：模型给真实类别的概率越小，这个结果就越让人意外，对应的数也越大。'
    const second = '真实分布 p 决定每个类别出现多少。'
    const data: WhiteboardData = {
      kind: 'steps',
      title: '“交叉熵”这个名字在说什么',
      steps: [{ say: first }, { say: second }, { md: '这就是**交叉熵**。' }],
      svg: '<svg viewBox="0 0 600 520"><g data-say="1"><text x="30" y="38">先看右列：概率 q 越小，−ln q 越大。</text></g></svg>',
    }
    const askHandler = vi.fn()
    const wrapper = mount(WhiteboardCard, { props: { data, askHandler } })
    try {
      expect(wrapper.get('.step-caption-text').text()).toBe(first)
      expect(wrapper.get('.wb-stage [data-say]').text()).toContain('先看右列')
      await wrapper.get('.tools button').trigger('click')
      expect(askHandler.mock.calls[0][0]).toContain(first)
      await wrapper.get('button[title="全屏放大查看"]').trigger('click')
      const modal = document.body.querySelector('.wb-zoom-modal')!
      expect(modal.querySelector('.step-caption-text')?.textContent).toBe(first)
      const next = modal.querySelector<HTMLButtonElement>('.wb-nav-btn.primary')!
      next.click()
      await nextTick()
      expect(modal.querySelector('.step-caption-text')?.textContent).toBe(second)
      expect(wrapper.get('.step-caption-text').text()).toBe(second)
      next.click()
      await nextTick()
      expect(modal.querySelector('.step-caption-text strong')?.textContent).toBe('交叉熵')
    } finally {
      wrapper.unmount()
    }
  })

  it('advances a step card with scoped left and right arrow shortcuts', async () => {
    const data: WhiteboardData = {
      kind: 'steps', title: '键盘翻页', steps: [{ say: '第一步' }, { say: '第二步' }],
      svg: '<svg viewBox="0 0 600 320"><text x="10" y="20">图</text></svg>',
    }
    const wrapper = mount(WhiteboardCard, { props: { data } })
    const card = wrapper.get('.wb-card')
    try {
      expect(wrapper.get('.wb-step-counter').text()).toBe('1 / 2')
      await card.trigger('keydown', { key: 'ArrowRight', code: 'ArrowRight' })
      expect(wrapper.get('.wb-step-counter').text()).toBe('2 / 2')
      await card.trigger('keydown', { key: 'ArrowLeft', code: 'ArrowLeft' })
      expect(wrapper.get('.wb-step-counter').text()).toBe('1 / 2')
    } finally {
      wrapper.unmount()
    }
  })

  it('never overlays previous page onto next page across manual and auto playback', async () => {
    // Provide deterministic getBoundingClientRect for SVG primitives under jsdom
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      const tag = this.tagName.toLowerCase()
      if (tag === 'rect') {
        const x = Number(this.getAttribute('x') || 0)
        const y = Number(this.getAttribute('y') || 0)
        const w = Number(this.getAttribute('width') || 0)
        const h = Number(this.getAttribute('height') || 0)
        return {
          x,
          y,
          left: x,
          top: y,
          right: x + w,
          bottom: y + h,
          width: w,
          height: h,
          toJSON: () => ({}),
        }
      }
      if (tag === 'text') {
        const x = Number(this.getAttribute('x') || 0)
        const y = Number(this.getAttribute('y') || 0)
        const w = Math.max(60, (this.textContent || '').trim().length * 14)
        const h = 20
        return {
          x,
          y: y - 16,
          left: x,
          top: y - 16,
          right: x + w,
          bottom: y + 4,
          width: w,
          height: h,
          toJSON: () => ({}),
        }
      }
      return {
        x: 0,
        y: 0,
        left: 0,
        top: 0,
        right: 0,
        bottom: 0,
        width: 0,
        height: 0,
        toJSON: () => ({}),
      }
    })

    const data: WhiteboardData = {
      kind: 'steps',
      title: '播放防叠加测试',
      steps: [{ say: '第1步' }, { say: '第2步' }, { say: '第3步' }],
      svg:
        '<svg viewBox="0 0 600 400">' +
        '<g data-step="1-1" data-say="1"><text x="20" y="360">第1页固定栏讲解</text></g>' +
        '<g data-step="2-2" data-say="2"><text x="20" y="360">第2页固定栏讲解</text></g>' +
        '<g data-step="3-3" data-say="3"><text x="20" y="360">第3页固定栏讲解</text></g>' +
        '<g data-step="1"><rect x="30" y="30" width="540" height="260" style="fill:var(--sheet)"/><text x="50" y="80">第1页画面</text></g>' +
        '<g data-step="2"><rect x="30" y="30" width="540" height="260" style="fill:var(--sheet)"/><text x="50" y="80">第2页画面</text></g>' +
        '<g data-step="3"><rect x="30" y="30" width="540" height="260" style="fill:var(--sheet)"/><text x="50" y="80">第3页画面</text></g>' +
        '</svg>',
    }

    const wrapper = mount(WhiteboardCard, { props: { data } })
    await nextTick()

    const stage = wrapper.find('.wb-stage').element
    const say1 = stage.querySelector('[data-say="1"]')!
    const say2 = stage.querySelector('[data-say="2"]')!
    const say3 = stage.querySelector('[data-say="3"]')!
    const scene1 = stage.querySelector('[data-step="1"]')!
    const scene2 = stage.querySelector('[data-step="2"]')!
    const scene3 = stage.querySelector('[data-step="3"]')!

    // Step 1
    expect(say1.classList.contains('st-off')).toBe(false)
    expect(scene1.classList.contains('st-off')).toBe(false)
    expect(say2.classList.contains('st-off')).toBe(true)
    expect(scene2.classList.contains('st-off')).toBe(true)

    // Start auto-play -> advances to Step 2
    await wrapper.find('button[title="自动分步播放"]').trigger('click')
    vi.advanceTimersByTime(2600)
    await nextTick()

    expect(say1.classList.contains('st-off')).toBe(true)
    expect(scene1.classList.contains('st-off')).toBe(true)
    expect(say2.classList.contains('st-off')).toBe(false)
    expect(scene2.classList.contains('st-off')).toBe(false)
    expect(say3.classList.contains('st-off')).toBe(true)
    expect(scene3.classList.contains('st-off')).toBe(true)

    // Auto-play -> advances to Step 3
    vi.advanceTimersByTime(2600)
    await nextTick()

    expect(say1.classList.contains('st-off')).toBe(true)
    expect(scene1.classList.contains('st-off')).toBe(true)
    expect(say2.classList.contains('st-off')).toBe(true)
    expect(scene2.classList.contains('st-off')).toBe(true)
    expect(say3.classList.contains('st-off')).toBe(false)
    expect(scene3.classList.contains('st-off')).toBe(false)

    // Replay from Step 3 -> resets cleanly to Step 1
    await wrapper.find('button[title="暂停自动讲解"], button[title="自动分步播放"]').trigger('click')
    await nextTick()
    if (wrapper.find('.wb-step-counter').text().trim() === '3 / 3') {
      await wrapper.find('button[title="自动分步播放"]').trigger('click')
      await nextTick()
    }
    expect(wrapper.find('.wb-step-counter').text().trim()).toBe('1 / 3')
    expect(say1.classList.contains('st-off')).toBe(false)
    expect(scene1.classList.contains('st-off')).toBe(false)
    expect(say2.classList.contains('st-off')).toBe(true)
    expect(scene2.classList.contains('st-off')).toBe(true)
    expect(say3.classList.contains('st-off')).toBe(true)
    expect(scene3.classList.contains('st-off')).toBe(true)

    wrapper.unmount()
  })

  it('syncs zoom lightbox immediately on current step without leaking previous page', async () => {
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      const tag = this.tagName.toLowerCase()
      if (tag === 'text') {
        const x = Number(this.getAttribute('x') || 0)
        const y = Number(this.getAttribute('y') || 0)
        return {
          x,
          y: y - 16,
          left: x,
          top: y - 16,
          right: x + 160,
          bottom: y + 4,
          width: 160,
          height: 20,
          toJSON: () => ({}),
        }
      }
      return {
        x: 0,
        y: 0,
        left: 0,
        top: 0,
        right: 0,
        bottom: 0,
        width: 0,
        height: 0,
        toJSON: () => ({}),
      }
    })

    const data: WhiteboardData = {
      kind: 'steps',
      title: '全屏放大同步测试',
      steps: [{ say: '第1步' }, { say: '第2步' }],
      svg:
        '<svg viewBox="0 0 600 320">' +
        '<g data-say="1"><text x="20" y="280">第1页同位置解说</text></g>' +
        '<g data-say="2"><text x="20" y="280">第2页同位置解说</text></g>' +
        '</svg>',
    }

    const wrapper = mount(WhiteboardCard, { props: { data }, attachTo: document.body })
    await nextTick()

    // Advance manually to Step 2
    await wrapper.find('button.wb-nav-btn.primary').trigger('click')
    await nextTick()

    // Open full-screen zoom modal
    await wrapper.find('button[title="全屏放大查看"]').trigger('click')
    await nextTick()

    const zoomStage = document.body.querySelector('.wb-stage-zoom')!
    expect(zoomStage).toBeTruthy()
    expect(zoomStage.querySelector('[data-say="1"]')?.classList.contains('st-off')).toBe(true)
    expect(zoomStage.querySelector('[data-say="2"]')?.classList.contains('st-off')).toBe(false)

    wrapper.unmount()
  })

  it('preserves non-overlapping cumulative build-up and dims past sidebar captions', async () => {
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      const tag = this.tagName.toLowerCase()
      if (tag === 'rect') {
        const x = Number(this.getAttribute('x') || 0)
        const y = Number(this.getAttribute('y') || 0)
        const w = Number(this.getAttribute('width') || 0)
        const h = Number(this.getAttribute('height') || 0)
        return {
          x,
          y,
          left: x,
          top: y,
          right: x + w,
          bottom: y + h,
          width: w,
          height: h,
          toJSON: () => ({}),
        }
      }
      if (tag === 'text') {
        const x = Number(this.getAttribute('x') || 0)
        const y = Number(this.getAttribute('y') || 0)
        return {
          x,
          y: y - 16,
          left: x,
          top: y - 16,
          right: x + 120,
          bottom: y + 4,
          width: 120,
          height: 20,
          toJSON: () => ({}),
        }
      }
      return {
        x: 0,
        y: 0,
        left: 0,
        top: 0,
        right: 0,
        bottom: 0,
        width: 0,
        height: 0,
        toJSON: () => ({}),
      }
    })

    const data: WhiteboardData = {
      kind: 'steps',
      title: '累积边讲边画测试',
      steps: [{ say: '第1步' }, { say: '第2步' }, { say: '第3步' }],
      svg:
        '<svg viewBox="0 0 600 360">' +
        '<g data-step="1"><rect x="20" y="30" width="140" height="60" style="fill:var(--sheet)"/><text x="40" y="65">步骤一</text></g>' +
        '<g data-say="1"><text x="340" y="65">右侧解说一</text></g>' +
        '<g data-step="2"><rect x="20" y="130" width="140" height="60" style="fill:var(--sheet)"/><text x="40" y="165">步骤二</text></g>' +
        '<rect data-step="2-2" x="16" y="126" width="148" height="68" style="fill:none;stroke:var(--marker);stroke-width:3"/>' +
        '<g data-say="2"><text x="340" y="165">右侧解说二</text></g>' +
        '<g data-step="3"><rect x="20" y="230" width="140" height="60" style="fill:var(--sheet)"/><text x="40" y="265">步骤三</text></g>' +
        '<g data-say="3"><text x="340" y="265">右侧解说三</text></g>' +
        '</svg>',
    }

    const wrapper = mount(WhiteboardCard, { props: { data } })
    await nextTick()
    const stage = wrapper.find('.wb-stage').element

    // Jump to Step 2
    await wrapper.find('button.wb-nav-btn.primary').trigger('click')
    await nextTick()
    expect(stage.querySelector('[data-step="1"]')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('[data-step="2"]')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('[data-step="2-2"]')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('[data-say="1"]')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('[data-say="1"]')?.classList.contains('st-said')).toBe(true)
    expect(stage.querySelector('[data-say="2"]')?.classList.contains('st-off')).toBe(false)

    // Jump to Step 3 -> focus halo 2-2 disappears while boxes 1, 2, 3 remain accumulated
    await wrapper.find('button.wb-nav-btn.primary').trigger('click')
    await nextTick()
    expect(stage.querySelector('[data-step="1"]')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('[data-step="2"]')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('[data-step="3"]')?.classList.contains('st-off')).toBe(false)
    expect(stage.querySelector('[data-step="2-2"]')?.classList.contains('st-off')).toBe(true)

    wrapper.unmount()
  })

  it('renders formula cards with wrapped delimiters, TeX symbols, and inline math in explanations', async () => {
    vi.useRealTimers()
    const data: WhiteboardData = {
      kind: 'formula',
      title: '欧拉公式拆解',
      steps: [],
      svg: '',
      tex: '$$e^{i\\pi} + 1 = 0$$',
      parts: [
        { sym: '\\pi', means: '圆周率，满足 \\(C = 2\\pi r\\)' },
        { sym: 'PID', means: '普通英文缩写不应按斜体数学符号渲染' },
      ],
      read: '把 $e^{i\\theta}$ 转半圈恰好落到 $-1$',
    }

    const wrapper = mount(WhiteboardCard, { props: { data } })
    await vi.waitFor(() => {
      expect(wrapper.find('.wb-formula-tex .katex-display').exists()).toBe(true)
    })
    expect(wrapper.find('.wb-formula-tex .katex-error').exists()).toBe(false)
    const chips = wrapper.findAll('.wb-part-chip')
    expect(chips[0].find('dt .katex').exists()).toBe(true)
    expect(chips[0].find('dd .katex').exists()).toBe(true)
    expect(chips[1].find('dt .katex').exists()).toBe(false)
    expect(chips[1].find('dt').text()).toBe('PID')
    expect(wrapper.find('.wb-takeaway .katex').exists()).toBe(true)
    wrapper.unmount()
  })
})
