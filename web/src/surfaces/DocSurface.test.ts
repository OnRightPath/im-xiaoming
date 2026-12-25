// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import DocSurface from './DocSurface.vue'

it('preserves newer keystrokes through save and refresh, resetting only on file switch', async () => {
  const wrapper = mount(DocSurface, { props: {
    filePath: 'a.md', content: 'zero', anchors: [], beforeContent: null, showInlineDiff: false,
  } })
  await wrapper.findAll('button').find(b => b.text() === '编辑')!.trigger('click')
  const area = wrapper.get('textarea')
  await area.setValue('one')
  await area.trigger('keydown', { ctrlKey: true, key: 's' })
  await wrapper.setProps({ saving: true })
  await area.setValue('two')
  await area.trigger('keydown', { ctrlKey: true, key: 's' })
  await wrapper.setProps({ content: 'one', saving: false })
  expect(wrapper.emitted('directEdit')).toEqual([['one']])
  expect(area.element.value).toBe('two')
  await wrapper.setProps({ content: 'from server' })
  expect(area.element.value).toBe('two')
  await wrapper.setProps({ filePath: 'b.md', content: 'new file' })
  expect(wrapper.find('textarea').exists()).toBe(false)
  wrapper.unmount()
})

it('hides edit and save controls and displays a read-only pill when readOnly is true', async () => {
  const wrapper = mount(DocSurface, { props: {
    filePath: 'notes.ts', content: 'const x = 1\nconst y = 2', anchors: [], beforeContent: null, showInlineDiff: false, readOnly: true,
  } })
  try {
    expect(wrapper.find('.doc-ro-pill').text()).toBe('只读')
    expect(wrapper.findAll('button').some(b => b.text() === '编辑')).toBe(false)
    expect(wrapper.findAll('button').some(b => b.text() === '保存')).toBe(false)
    const lnBtn = wrapper.find('.ln-btn')
    if (lnBtn.exists()) {
      await lnBtn.trigger('click')
      expect(wrapper.emitted('pick')).toBeUndefined()
    }
  } finally {
    wrapper.unmount()
  }
})
