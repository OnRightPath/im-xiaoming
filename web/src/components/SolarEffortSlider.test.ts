// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SolarEffortSlider, { type EffortChoice } from './SolarEffortSlider.vue'

const CHOICES: EffortChoice[] = [
  { value: 'low', label: '低', title: '快速响应' },
  { value: 'medium', label: '中', title: '日常均衡' },
  { value: 'high', label: '高', title: '复杂推理' },
  { value: 'xhigh', label: '极高', title: '深度规划' },
]

function mockReducedMotion(matches: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)' ? matches : false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })),
  })
}

describe('SolarEffortSlider (Day Sunrise Arc / Night Moonrise Arc)', () => {
  const spyRaf = () => vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
  let rafSpy: ReturnType<typeof spyRaf>

  beforeEach(() => {
    document.documentElement.setAttribute('data-theme', 'light')
    document.documentElement.removeAttribute('data-theme-base')
    mockReducedMotion(false)
    rafSpy = spyRaf()
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('stays completely idle on mount without scheduling continuous rAF', () => {
    const wrapper = mount(SolarEffortSlider, {
      props: { choices: CHOICES, modelValue: 'medium' },
    })

    expect(rafSpy).not.toHaveBeenCalled()
    expect(wrapper.attributes('data-celestial-mode')).toBe('sun')
    expect(wrapper.find('.sun-disc').exists()).toBe(true)
    expect(wrapper.find('.moon-phase').exists()).toBe(false)
    expect(wrapper.findAll('.sun-rays line')).toHaveLength(8)
    wrapper.unmount()
  })

  it('recomputes the orbit when the native level count changes at the same selected index', async () => {
    mockReducedMotion(true)
    const wrapper = mount(SolarEffortSlider, { props: { choices: CHOICES, modelValue: 'medium' } })
    const position = () => (wrapper.find('.celestial-knob').attributes('transform') || '').match(/[\d.]+/g)!.map(Number)
    const before = position()
    const expanded = [...CHOICES, { value: 'ultra', label: 'Ultra', title: '' }, { value: 'max', label: 'Maximum', title: '' }]
    await wrapper.setProps({ choices: expanded })
    const after = position()
    expect(after[0]).toBeLessThan(before[0]!)
    expect(after[1]).toBeGreaterThan(before[1]!)
    expect(wrapper.findAll('.solar-tick').map((el) => el.text())).toEqual(expanded.map((c) => c.label))
    await wrapper.setProps({ choices: [expanded[1]!] })
    expect(wrapper.attributes('aria-valuemax')).toBe('0')
    expect(position().every(Number.isFinite)).toBe(true)
    wrapper.unmount()
  })

  it('keeps all levels selectable as the rail switches between inline and three columns', async () => {
    mockReducedMotion(true)
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(318)
    const wrapper = mount(SolarEffortSlider, { props: { choices: CHOICES, modelValue: 'high' } })
    await nextTick()
    const ticks = wrapper.get('.solar-ticks')
    expect(ticks.classes()).not.toContain('grid')
    await wrapper.setProps({ compact: true })
    expect(ticks.attributes('style')).toContain('repeat(3,')
    const choices = [...CHOICES, { value: 'extra', label: 'Extra', title: '' }, { value: 'max', label: 'Max', title: '' }]
    await wrapper.setProps({ compact: false, choices })
    expect(ticks.attributes('style')).toContain('repeat(3,')
    const buttons = wrapper.findAll('.solar-tick')
    expect(buttons.map(button => button.text())).toEqual(choices.map(choice => choice.label))
    expect(buttons[2]!.attributes('aria-pressed')).toBe('true')
    await buttons[5]!.trigger('click')
    expect(wrapper.emitted('select')?.[0]).toEqual(['max', { autoClose: false }])
    await wrapper.setProps({ choices: CHOICES })
    expect(ticks.classes()).not.toContain('grid')
    wrapper.unmount()
  })

  it('uses rendered label widths to avoid collisions and recovers after a wider resize', async () => {
    mockReducedMotion(true)
    const observe = vi.fn()
    const disconnect = vi.fn()
    let resize!: (width: number) => void
    vi.stubGlobal('ResizeObserver', class {
      constructor(cb: (entries: unknown[]) => void) {
        resize = width => cb([{ contentRect: { width } }])
      }
      observe = observe
      disconnect = disconnect
    })
    try {
      vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(84)
      const wrapper = mount(SolarEffortSlider, { props: { choices: CHOICES.slice(0, 3), modelValue: 'high' } })
      await nextTick()
      expect(wrapper.get('.solar-ticks').classes()).toContain('grid')
      resize(360)
      await nextTick()
      expect(wrapper.get('.solar-ticks').classes()).not.toContain('grid')
      expect(wrapper.get('.solar-tick.active').text()).toBe('高')
      wrapper.unmount()
      expect(disconnect).toHaveBeenCalled()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('animates rising and falling continuously, then stops requesting frames', async () => {
    const frames: FrameRequestCallback[] = []
    rafSpy.mockImplementation((cb) => { frames.push(cb); return frames.length })
    const wrapper = mount(SolarEffortSlider, { props: { choices: CHOICES, modelValue: 'low' } })
    const y = () => Number(wrapper.find('.celestial-knob').attributes('transform')!.match(/[\d.]+/g)![1])
    const lowY = y()
    let time = 16
    const step = async () => { frames.shift()?.(time); time += 16; await nextTick() }
    const settle = async () => { for (let i = 0; frames.length && i < 120; i++) await step(); expect(frames).toHaveLength(0) }
    await wrapper.setProps({ modelValue: 'xhigh' })
    await step()
    const risingY = y()
    expect(risingY).toBeLessThan(lowY)
    await settle()
    const highY = y()
    expect(highY).toBeLessThan(risingY)
    await wrapper.setProps({ modelValue: 'low' })
    await step()
    expect(y()).toBeGreaterThan(highY)
    expect(y()).toBeLessThan(lowY)
    await settle()
    expect(y()).toBe(lowY)
    wrapper.unmount()
  })

  it('hides sun rays at lowest stop and switches cleanly to waxing moon in dark theme', async () => {
    const wrapper = mount(SolarEffortSlider, {
      props: { choices: CHOICES, modelValue: 'low' },
    })

    expect(wrapper.find('.sun-rays').exists()).toBe(false)

    // Switch document theme to dark — MutationObserver should switch to Moonrise Arc
    document.documentElement.setAttribute('data-theme', 'dark')
    await nextTick()
    await Promise.resolve()
    await nextTick()

    expect(wrapper.attributes('data-celestial-mode')).toBe('moon')
    expect(wrapper.find('.sun-disc').exists()).toBe(false)
    expect(wrapper.find('.moon-phase').exists()).toBe(true)
    expect(wrapper.find('.moon-earthshine').exists()).toBe(true)

    const crescentPath = wrapper.find('.moon-phase').attributes('d') || ''
    // At low effort (crescent), terminator sweeps clockwise (sweep=1)
    expect(crescentPath).toContain('0 0 1 0')

    // At max effort (full moon) under reduced motion, snaps to full circle & fades out earthshine
    mockReducedMotion(true)
    const fullWrapper = mount(SolarEffortSlider, {
      props: { choices: CHOICES, modelValue: 'xhigh' },
    })
    expect(fullWrapper.attributes('data-celestial-mode')).toBe('moon')
    const fullPath = fullWrapper.find('.moon-phase').attributes('d') || ''
    expect(fullPath).toContain('0 0 0 0')
    expect(fullWrapper.find('.moon-earthshine').exists()).toBe(false)

    wrapper.unmount()
    fullWrapper.unmount()
  })

  it('preserves pointer scrubbing preview/select emits, tick clicks, and keyboard navigation', async () => {
    const wrapper = mount(SolarEffortSlider, {
      props: { choices: CHOICES, modelValue: 'low' },
    })

    const stage = wrapper.find('.solar-stage')
    vi.spyOn(stage.element, 'getBoundingClientRect').mockReturnValue({
      left: 0,
      top: 0,
      width: 256,
      height: 46,
      right: 256,
      bottom: 46,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })

    // Pointer down near right edge -> preview xhigh, then pointerup -> select xhigh
    await stage.trigger('pointerdown', { button: 0, pointerType: 'mouse', pointerId: 1, clientX: 240 })
    expect(wrapper.emitted('preview')?.[0]).toEqual([CHOICES[3]])

    await stage.trigger('pointermove', { pointerId: 1, clientX: 165 })
    expect(wrapper.emitted('preview')?.[1]).toEqual([CHOICES[2]])

    await stage.trigger('pointerup', { pointerId: 1, clientX: 165 })
    expect(wrapper.emitted('preview')?.[2]).toEqual([null])
    expect(wrapper.emitted('select')?.[0]).toEqual(['high', { autoClose: false }])

    // Tick click
    await wrapper.findAll('.solar-tick')[1]!.trigger('click')
    expect(wrapper.emitted('select')?.[1]).toEqual(['medium', { autoClose: false }])

    // Keyboard right arrow from activeIndex=0 -> medium
    await wrapper.trigger('keydown.right')
    expect(wrapper.emitted('select')?.[2]).toEqual(['medium', { autoClose: false }])

    wrapper.unmount()
  })

  it('marks the default effort stop with a star indicator while preserving tick labels', async () => {
    const wrapper = mount(SolarEffortSlider, {
      props: { choices: CHOICES, modelValue: 'low', defaultValue: 'high' },
    })

    const ticks = wrapper.findAll('.solar-tick')
    expect(ticks.map((el) => el.text())).toEqual(CHOICES.map((c) => c.label))
    expect(ticks[2]!.classes()).toContain('is-default')
    expect(ticks[2]!.find('.solar-tick-star').exists()).toBe(true)
    expect(ticks[0]!.find('.solar-tick-star').exists()).toBe(false)

    await wrapper.setProps({ defaultValue: '' })
    expect(wrapper.find('.solar-tick-star').exists()).toBe(false)
    wrapper.unmount()
  })
})
