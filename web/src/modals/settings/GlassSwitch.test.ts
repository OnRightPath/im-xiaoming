// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import GlassSwitch from './GlassSwitch.vue'

describe('GlassSwitch (Kyant LiquidToggle port)', () => {
  it('toggles via click and exposes accessible switch state', async () => {
    const wrapper = mount(GlassSwitch, {
      props: { modelValue: false, label: '启用液态玻璃' },
    })
    const btn = wrapper.find('button[role="switch"]')
    expect(btn.attributes('aria-checked')).toBe('false')
    expect(btn.classes()).not.toContain('checked')

    await btn.trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[true]])
    wrapper.unmount()
  })

  it('morphs thumb into transparent liquid droplet on press and commits on drag', async () => {
    const wrapper = mount(GlassSwitch, {
      props: { modelValue: false, label: '拖拽开关' },
    })
    const btn = wrapper.find('button[role="switch"]')
    const thumb = wrapper.find('.glass-switch-thumb')

    await btn.trigger('pointerdown', { pointerId: 1, button: 0, pointerType: 'mouse', clientX: 10 })
    expect(thumb.classes()).toContain('is-liquid')
    expect(thumb.attributes('data-kyant-glass')).toBe('thumb')

    await btn.trigger('pointermove', { pointerId: 1, clientX: 30 })
    expect(btn.classes()).toContain('dragging')

    await btn.trigger('pointerup', { pointerId: 1, clientX: 30 })
    expect(thumb.classes()).not.toContain('is-liquid')
    expect(wrapper.emitted('update:modelValue')).toEqual([[true]])
    wrapper.unmount()
  })
})
