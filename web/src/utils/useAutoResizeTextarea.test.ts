// @vitest-environment jsdom
import { defineComponent, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { useAutoResizeTextarea } from './useAutoResizeTextarea'

describe('useAutoResizeTextarea', () => {
  it('grows on the first wrapped paragraph selected from drafts', () => {
    const el = document.createElement('textarea')
    Object.defineProperty(el, 'clientHeight', { value: 46 })
    Object.defineProperty(el, 'scrollHeight', { value: 500 })
    const wrapper = mount(defineComponent({
      setup() {
        useAutoResizeTextarea(ref(el), 168).applyNow('长段落'.repeat(300))
        return () => null
      },
    }))
    expect(el.style.height).toBe('168px')
    wrapper.unmount()
  })

  it('avoids height=auto thrash while typing forward, skips unchanged writes, and clears with zero scrollHeight reads', () => {
    const el = document.createElement('textarea')
    let mockScrollHeight = 28
    const scrollHeightGetter = vi.fn(() => mockScrollHeight)
    Object.defineProperty(el, 'scrollHeight', {
      configurable: true,
      get: scrollHeightGetter,
    })

    const heightWrites: string[] = []
    const origStyle = el.style
    const setHeightSpy = vi.spyOn(origStyle, 'height', 'set').mockImplementation((v: string) => {
      heightWrites.push(v)
    })

    const elRef = ref<HTMLTextAreaElement | null>(el)
    let api!: ReturnType<typeof useAutoResizeTextarea>

    const Host = defineComponent({
      setup() {
        api = useAutoResizeTextarea(elRef, 120)
        return () => null
      },
    })
    const wrapper = mount(Host)

    // 1. Single-line typing: measures once, stays at natural height (no 'auto' write, no redundant height write)
    el.value = 'hello'
    api.applyNow('hello')
    expect(heightWrites).toEqual([])
    expect(scrollHeightGetter).toHaveBeenCalledTimes(1)

    el.value = 'hello world'
    api.applyNow('hello world')
    expect(heightWrites).toEqual([])

    // 2. Backspace while still on natural 1-line height: zero scrollHeight reads, zero writes
    scrollHeightGetter.mockClear()
    el.value = 'hello'
    api.applyNow('hello')
    expect(scrollHeightGetter).toHaveBeenCalledTimes(0)
    expect(heightWrites).toEqual([])

    // 3. Wrap onto 2 lines -> writes exact pixel height once without writing 'auto' first
    mockScrollHeight = 56
    el.value = 'hello\nworld'
    api.applyNow('hello\nworld')
    expect(heightWrites).toEqual(['56px'])

    // Typing more on line 2 with same height -> zero additional writes
    el.value = 'hello\nworld!'
    api.applyNow('hello\nworld!')
    expect(heightWrites).toEqual(['56px'])

    // 4. Grow past maxHeight -> clamps to 120px, then further growth skips scrollHeight reads completely
    mockScrollHeight = 160
    el.value = 'hello\nworld!\nline 3\nline 4\nline 5\nline 6'
    api.applyNow(el.value)
    expect(heightWrites).toEqual(['56px', '120px'])

    scrollHeightGetter.mockClear()
    el.value = 'hello\nworld!\nline 3\nline 4\nline 5\nline 6\nline 7'
    api.applyNow(el.value)
    expect(scrollHeightGetter).toHaveBeenCalledTimes(0)
    expect(heightWrites).toEqual(['56px', '120px'])

    // 5. Shrinking from expanded height resets to 'auto' to re-measure, then restores natural '' when back to 1 line
    mockScrollHeight = 28
    el.value = 'a'
    api.applyNow('a')
    expect(heightWrites).toEqual(['56px', '120px', 'auto', ''])

    // 6. Clearing to empty performs zero scrollHeight reads
    mockScrollHeight = 72
    el.value = 'x\ny\nz'
    api.applyNow(el.value)
    scrollHeightGetter.mockClear()
    heightWrites.length = 0
    el.value = ''
    api.applyNow('')
    expect(scrollHeightGetter).toHaveBeenCalledTimes(0)
    expect(heightWrites).toEqual([''])

    setHeightSpy.mockRestore()
    wrapper.unmount()
  })
})
